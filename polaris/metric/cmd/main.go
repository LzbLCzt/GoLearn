package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	rlimitV2 "git.woa.com/polaris/polaris-server-api/api/metric/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// totalFlags 支持 -total 参数重复出现，每次追加一个时间粒度的配额配置
type totalFlags []string

// String flag.Value 接口实现
func (f *totalFlags) String() string {
	return strings.Join(*f, " | ")
}

// Set flag.Value 接口实现，每次 -total 调用追加一项
func (f *totalFlags) Set(value string) error {
	*f = append(*f, value)
	return nil
}

func main() {
	var (
		serverAddr  string
		namespace   string
		service     string
		labels      string
		clientID    string
		quotaMode   string
		dialTimeout time.Duration
		callTimeout time.Duration
		totals      totalFlags
		count       int
	)
	flag.StringVar(&serverAddr, "addr", "9.134.117.127:8090", "限流 metric 服务 gRPC 地址")
	flag.StringVar(&namespace, "namespace", "", "北极星命名空间（必填）")
	flag.StringVar(&service, "service", "", "北极星服务名（必填）")
	flag.StringVar(&labels, "labels", "", "限流自定义标签")
	flag.StringVar(&clientID, "client-id", "", "客户端唯一标识，不填则自动生成")
	flag.StringVar(&quotaMode, "quota-mode", "WHOLE", "配额阈值模式：WHOLE(整体阈值)/DIVIDE(单机均分阈值)")
	flag.DurationVar(&dialTimeout, "dial-timeout", 3000*time.Second, "gRPC 拨号超时")
	flag.DurationVar(&callTimeout, "call-timeout", 3000*time.Second, "整个 Service 流会话的超时时间（覆盖全部 count 次请求）")
	flag.Var(&totals, "total",
		"限流时间粒度配额，格式: duration=秒数,maxAmount=阈值，可重复传入，不传则使用默认值 duration=1,maxAmount=100")
	flag.IntVar(&count, "count", 1, "请求次数，复用同一个请求体，在同一个 stream 上重复 Send/Recv")
	flag.Parse()

	if count <= 0 {
		log.Fatalf("count 必须为正整数，当前=%d", count)
	}

	if namespace == "" || service == "" {
		flag.Usage()
		log.Fatalf("namespace 和 service 参数必填")
	}
	mode, err := parseQuotaMode(quotaMode)
	if err != nil {
		log.Fatalf("解析 -quota-mode 失败: %v", err)
	}
	totalParams, err := parseTotals(totals)
	if err != nil {
		log.Fatalf("解析 -total 参数失败: %v", err)
	}

	// 构造请求体，字段与 Java doRemoteInit/buildInitRequest 一一对应
	initParam := InitRequestParam{
		ClientID:  clientID,
		Namespace: namespace,
		Service:   service,
		Labels:    labels,
		QuotaMode: mode,
		Totals:    totalParams,
	}
	req := BuildRateLimitInitRequest(initParam)
	// 建立 gRPC 连接
	dialCtx, dialCancel := context.WithTimeout(context.Background(), dialTimeout)
	defer dialCancel()
	conn, err := grpc.DialContext(dialCtx, serverAddr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithBlock(),
	)
	if err != nil {
		log.Fatalf("连接服务器 %s 失败: %v", serverAddr, err)
	}
	defer conn.Close()
	// 建立限流 Service 双向流，发送 init 请求并等待一次应答
	client := rlimitV2.NewRateLimitGRPCV2Client(conn)
	callCtx, callCancel := context.WithTimeout(context.Background(), callTimeout)
	defer callCancel()
	stream, err := client.Service(callCtx)
	if err != nil {
		log.Fatalf("创建 Service 流失败: %v", err)
	}
	//fmt.Println("========== init 请求 ==========")
	//fmt.Printf("Server    : %s\n", serverAddr)
	fmt.Printf("ClientId  : %s\n", clientID)
	//fmt.Printf("Namespace : %s\n", namespace)
	//fmt.Printf("Service   : %s\n", service)
	//fmt.Printf("Labels    : %s\n", labels)
	//fmt.Printf("QuotaMode : %s\n", quotaMode)
	//fmt.Printf("Totals    : %v\n", totalParams)

	// 复用同一个 req，在同一个 stream 上重复 Send/Recv count 次
	for i := 1; i <= count; i++ {
		if err := stream.Send(req); err != nil {
			log.Fatalf("第 %d 次发送 init 请求失败: %v", i, err)
		}
		resp, err := stream.Recv()
		if err != nil {
			log.Fatalf("第 %d 次接收 init 应答失败: %v", i, err)
		}

		initResp := resp.GetRateLimitInitResponse()
		fmt.Printf("========== 第 %d/%d 次 init 应答 ==========\n", i, count)
		fmt.Printf("Code      : %d\n", initResp.GetCode())
		fmt.Printf("ClientKey : %d\n", initResp.GetClientKey())
		fmt.Printf("SlideCount: %d\n", initResp.GetSlideCount())
		fmt.Printf("Timestamp : %d\n", initResp.GetTimestamp())
		for j, counter := range initResp.GetCounters() {
			fmt.Printf("  [%d] duration=%ds counterKey=%d left=%d mode=%s clientCount=%d\n",
				j, counter.GetDuration(), counter.GetCounterKey(), counter.GetLeft(),
				counter.GetMode(), counter.GetClientCount())
		}
		fmt.Println("================================")
		time.Sleep(2 * time.Second)
	}
}

// parseQuotaMode 将字符串形式的配额阈值模式转换为 rlimitV2.QuotaMode
func parseQuotaMode(mode string) (rlimitV2.QuotaMode, error) {
	switch strings.ToUpper(mode) {
	case "WHOLE":
		return rlimitV2.QuotaMode_WHOLE, nil
	case "DIVIDE":
		return rlimitV2.QuotaMode_DIVIDE, nil
	default:
		return 0, fmt.Errorf("不支持的 quota-mode: %q，仅支持 WHOLE/DIVIDE", mode)
	}
}

// parseTotals 解析所有 -total 字符串为 QuotaTotalParam 列表，不传则返回默认值
func parseTotals(items []string) ([]QuotaTotalParam, error) {
	if len(items) == 0 {
		return []QuotaTotalParam{{DurationSecond: 1, MaxAmount: 100}}, nil
	}
	totals := make([]QuotaTotalParam, 0, len(items))
	for idx, raw := range items {
		total, err := parseOneTotal(raw)
		if err != nil {
			return nil, fmt.Errorf("第 %d 个 total 解析失败: %w", idx+1, err)
		}
		totals = append(totals, total)
	}
	return totals, nil
}

// parseOneTotal 解析单个 total 字符串：duration=秒数,maxAmount=阈值
func parseOneTotal(raw string) (QuotaTotalParam, error) {
	var total QuotaTotalParam
	for _, kv := range strings.Split(raw, ",") {
		kv = strings.TrimSpace(kv)
		if kv == "" {
			continue
		}
		eq := strings.Index(kv, "=")
		if eq <= 0 {
			return total, fmt.Errorf("非法 key=value 片段: %q", kv)
		}
		key := strings.TrimSpace(kv[:eq])
		value := strings.TrimSpace(kv[eq+1:])
		parsed, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return total, fmt.Errorf("%s 解析失败: %v", key, err)
		}
		switch key {
		case "duration":
			total.DurationSecond = uint32(parsed)
		case "maxAmount":
			total.MaxAmount = uint32(parsed)
		default:
			return total, fmt.Errorf("不支持的 key: %q", key)
		}
	}
	if total.DurationSecond == 0 {
		return total, fmt.Errorf("缺少 duration 字段, raw=%q", raw)
	}
	return total, nil
}
