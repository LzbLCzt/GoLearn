// Tencent is pleased to support the open source community by making Polaris available.
//
// Copyright (C) 2026 THL A29 Limited, a Tencent company. All rights reserved.
//
// Licensed under the BSD 3-Clause License (the "License");
// you may not use this file except in compliance with the License.

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	rlimitV2 "git.woa.com/polaris/polaris-server-api/api/metric/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const (
	// acquireInterval acquire 请求发送间隔
	acquireInterval = time.Second
	// quotaUsed 每次上报的已用配额数
	quotaUsed = uint32(1)
	// quotaLimited 每次上报的被限流数
	quotaLimited = uint32(0)
)

// acquireStream 限流服务双向流，作为函数签名的简短类型名
type acquireStream = rlimitV2.RateLimitGRPCV2_ServiceClient

// totalFlag 支持 -total 参数重复出现，每次追加一个时间粒度的配额配置
type totalFlag []string

// String flag.Value 接口实现
func (f *totalFlag) String() string {
	return strings.Join(*f, " | ")
}

// Set flag.Value 接口实现，每次 -total 调用追加一项
func (f *totalFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

// quotaTotal 单个时间粒度的配额配置
type quotaTotal struct {
	duration  uint32
	maxAmount uint32
}

func main() {
	var (
		serverAddr  string
		namespace   string
		service     string
		labels      string
		clientID    string
		count       int
		dialTimeout time.Duration
		callTimeout time.Duration
		totals      totalFlag
	)
	flag.StringVar(&serverAddr, "addr", "9.134.117.127:8090", "限流 metric 服务 gRPC 地址")
	flag.StringVar(&namespace, "namespace", "", "北极星命名空间（必填）")
	flag.StringVar(&service, "service", "", "北极星服务名（必填）")
	flag.StringVar(&labels, "labels", "", "限流自定义标签")
	flag.StringVar(&clientID, "client-id", "", "客户端唯一标识，不填则自动生成")
	flag.IntVar(&count, "count", 10, "acquire 请求次数，0 表示无限循环")
	flag.DurationVar(&dialTimeout, "dial-timeout", 5*time.Second, "gRPC 拨号超时")
	flag.DurationVar(&callTimeout, "call-timeout", 3000*time.Second, "流会话超时")
	flag.Var(&totals, "total", "限流配额，格式 duration=秒数,maxAmount=阈值，可重复，默认 1/1")
	flag.Parse()

	totalParams, err := parseTotals(totals)
	if err != nil {
		log.Fatalf("解析 -total 参数失败: %v", err)
	}
	if namespace == "" || service == "" {
		flag.Usage()
		log.Fatalf("-namespace 和 -service 参数必填")
	}
	if count < 0 {
		log.Fatalf("count 不能为负数，当前=%d", count)
	}
	if clientID == "" {
		clientID = fmt.Sprintf("acquire-%d", time.Now().UnixNano())
	}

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

	client := rlimitV2.NewRateLimitGRPCV2Client(conn)
	streamCtx, streamCancel := context.WithTimeout(context.Background(), callTimeout)
	defer streamCancel()
	stream, err := client.Service(streamCtx)
	if err != nil {
		log.Fatalf("创建 Service 流失败: %v", err)
	}

	if err := stream.Send(buildInitRequest(namespace, service, labels, clientID, totalParams)); err != nil {
		log.Fatalf("发送 init 请求失败: %v", err)
	}
	initResp, err := stream.Recv()
	if err != nil {
		log.Fatalf("接收 init 应答失败: %v", err)
	}
	clientKey, counterKeys, err := parseInitResponse(initResp)
	if err != nil {
		log.Fatalf("解析 init 应答失败: %v", err)
	}
	fmt.Printf("已连接 %s, init 成功: clientKey=%d, counterKeys=%v, count=%d\n",
		serverAddr, clientKey, counterKeys, count)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		sendAcquire(stream, clientKey, counterKeys, count, acquireInterval)
	}()
	go func() {
		defer wg.Done()
		receiveResponse(stream)
	}()
	wg.Wait()
}

// parseTotals 解析 -total 参数列表，未配置时返回默认 duration=1,maxAmount=1
func parseTotals(items []string) ([]quotaTotal, error) {
	if len(items) == 0 {
		return []quotaTotal{{duration: 1, maxAmount: 1}}, nil
	}
	totals := make([]quotaTotal, 0, len(items))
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
func parseOneTotal(raw string) (quotaTotal, error) {
	var total quotaTotal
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
			total.duration = uint32(parsed)
		case "maxAmount":
			total.maxAmount = uint32(parsed)
		default:
			return total, fmt.Errorf("不支持的 key: %q", key)
		}
	}
	if total.duration == 0 {
		return total, fmt.Errorf("缺少 duration 字段, raw=%q", raw)
	}
	return total, nil
}

// buildInitRequest 构造 INIT 请求，按配置的时间粒度在当前 stream 上注册客户端
func buildInitRequest(namespace, service, labels, clientID string, totals []quotaTotal) *rlimitV2.RateLimitRequest {
	initReq := &rlimitV2.RateLimitInitRequest{
		ClientId: clientID,
		Target: &rlimitV2.LimitTarget{
			Namespace: namespace,
			Service:   service,
			Labels:    labels,
		},
	}
	for _, total := range totals {
		initReq.Totals = append(initReq.Totals, &rlimitV2.QuotaTotal{
			Duration:  total.duration,
			MaxAmount: total.maxAmount,
		})
	}
	return &rlimitV2.RateLimitRequest{
		Cmd:                  rlimitV2.RateLimitCmd_INIT,
		RateLimitInitRequest: initReq,
	}
}

// parseInitResponse 从 INIT 应答中解析 clientKey 与全部 counterKey
func parseInitResponse(resp *rlimitV2.RateLimitResponse) (uint32, []uint32, error) {
	initResp := resp.GetRateLimitInitResponse()
	if initResp == nil {
		return 0, nil, fmt.Errorf("init 应答缺少 rateLimitInitResponse")
	}
	if initResp.GetCode() != uint32(rlimitV2.ExecuteSuccess) {
		return 0, nil, fmt.Errorf("init 返回错误码: %d", initResp.GetCode())
	}
	counters := initResp.GetCounters()
	if len(counters) == 0 {
		return 0, nil, fmt.Errorf("init 应答未返回 counter")
	}
	counterKeys := make([]uint32, 0, len(counters))
	for _, counter := range counters {
		counterKeys = append(counterKeys, counter.GetCounterKey())
	}
	return initResp.GetClientKey(), counterKeys, nil
}

// buildAcquireRequest 构造 ACQUIRE 上报请求，多个 counterKey 一次带入 QuotaUses
func buildAcquireRequest(clientKey uint32, counterKeys []uint32) *rlimitV2.RateLimitRequest {
	quotaUses := make([]*rlimitV2.QuotaSum, 0, len(counterKeys))
	for _, counterKey := range counterKeys {
		quotaUses = append(quotaUses, &rlimitV2.QuotaSum{
			CounterKey: counterKey,
			Used:       quotaUsed,
			Limited:    quotaLimited,
		})
	}
	return &rlimitV2.RateLimitRequest{
		Cmd: rlimitV2.RateLimitCmd_ACQUIRE,
		RateLimitReportRequest: &rlimitV2.RateLimitReportRequest{
			ClientKey: clientKey,
			QuotaUses: quotaUses,
			Timestamp: time.Now().UnixMilli(),
		},
	}
}

// sendAcquire 按 interval 定时发送 acquire 请求，count 为 0 时无限发送
func sendAcquire(stream acquireStream, clientKey uint32, counterKeys []uint32, count int, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	defer func() {
		if err := stream.CloseSend(); err != nil {
			fmt.Printf("关闭发送流失败: %v\n", err)
		}
	}()
	for i := 1; count == 0 || i <= count; i++ {
		<-ticker.C
		req := buildAcquireRequest(clientKey, counterKeys)
		fmt.Printf(">>> 第 %d 次 acquire: clientKey=%d counterKeys=%v\n", i, clientKey, counterKeys)
		if err := stream.Send(req); err != nil {
			fmt.Printf("第 %d 次发送 acquire 失败: %v\n", i, err)
			return
		}
	}
}

// receiveResponse 循环接收服务端应答并打印，流关闭后退出
func receiveResponse(stream acquireStream) {
	for i := 1; ; i++ {
		resp, err := stream.Recv()
		if err == io.EOF {
			fmt.Println("服务端已关闭应答流")
			return
		}
		if err != nil {
			fmt.Printf("接收应答失败: %v\n", err)
			return
		}
		report := resp.GetRateLimitReportResponse()
		fmt.Printf("========== 第 %d 次 acquire 应答 ==========\n", i)
		fmt.Printf("Code      : %d\n", report.GetCode())
		fmt.Printf("Timestamp : %d\n", report.GetTimestamp())
		for j, left := range report.GetQuotaLefts() {
			fmt.Printf("  [%d] counterKey=%d left=%d mode=%s clientCount=%d\n",
				j, left.GetCounterKey(), left.GetLeft(), left.GetMode(), left.GetClientCount())
		}
		fmt.Println("========================================")
	}
}
