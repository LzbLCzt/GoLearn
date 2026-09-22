// Package main 提供 Schedule 接口（Session 会话保持场景）的性能压测工具。
//
// 支持两种压测模型：
//   - QPS 模式（-qps > 0）：按目标 QPS 匀速发压，开模型；并发上限由 -concurrency 控制。
//   - 并发模式（-qps = 0）：固定 N 个 goroutine 持续打，闭模型，用于探测服务最大吞吐。
//
// 会话 ID 支持三种生成策略，用于对比「会话命中」与「首次建会话」两条路径的性能：
//   - fixed ：所有请求复用同一个 session_id（-session-id 非空时生效）
//   - pool  ：从 N 个会话中按轮转/随机取（-session-pool > 0）
//   - unique：每请求一个全新 session_id
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"git.woa.com/polaris/polaris-server-api/api/schedule"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// ---------- 全局统计 ----------

var (
	sentTotal   int64 // 成功收到响应的请求数
	failedTotal int64 // 失败（含超时）的请求数
	reusedTotal int64 // 返回 Reused=true 的请求数

	latAll   = newRecorder(2_000_000) // 全程延迟采样
	latWin   = newRecorder(200_000)   // 每秒窗口延迟采样
	nodeDist sync.Map                 // 节点分布: "host:port" -> *int64
	codeDist sync.Map                 // 响应码分布: uint32 -> *int64
	errDist  sync.Map                 // 错误分布: string -> *int64
)

// ---------- 延迟采样器 ----------

// recorder 收集延迟样本，样本量超过上限后转为蓄水池采样，避免压测时内存膨胀。
type recorder struct {
	mu    sync.Mutex
	buf   []time.Duration
	max   int
	seen  int64
	total int64
}

func newRecorder(max int) *recorder {
	return &recorder{max: max}
}

func (r *recorder) add(d time.Duration) {
	atomic.AddInt64(&r.total, 1)
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.buf) < r.max {
		r.buf = append(r.buf, d)
		return
	}
	// 已满：随机替换，保证样本仍近似无偏
	r.seen++
	r.buf[rand.Intn(len(r.buf))] = d
}

func (r *recorder) drain() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.buf
	r.buf = make([]time.Duration, 0, r.max)
	r.seen = 0
	return out
}

func (r *recorder) count() int64 { return atomic.LoadInt64(&r.total) }

// ---------- 分布统计helper ----------

func incStrMap(m *sync.Map, key string) {
	if v, ok := m.Load(key); ok {
		atomic.AddInt64(v.(*int64), 1)
		return
	}
	n := int64(1)
	if actual, loaded := m.LoadOrStore(key, &n); loaded {
		atomic.AddInt64(actual.(*int64), 1)
	}
}

func incUintMap(m *sync.Map, key uint32) { incStrMap(m, strconv.FormatUint(uint64(key), 10)) }

// topN 取出现次数最多的前 n 个 key
func topN(m *sync.Map, n int) []struct {
	Key   string
	Count int64
} {
	type kv struct {
		Key   string
		Count int64
	}
	var list []kv
	m.Range(func(k, v interface{}) bool {
		list = append(list, kv{k.(string), atomic.LoadInt64(v.(*int64))})
		return true
	})
	sort.Slice(list, func(i, j int) bool { return list[i].Count > list[j].Count })
	if len(list) > n {
		list = list[:n]
	}
	out := make([]struct {
		Key   string
		Count int64
	}, 0, len(list))
	for _, e := range list {
		out = append(out, e)
	}
	return out
}

// ---------- 分位数 ----------

type percentiles struct {
	Avg, P50, P90, P95, P99, P999, Max time.Duration
}

func calcPercentiles(samples []time.Duration) percentiles {
	if len(samples) == 0 {
		return percentiles{}
	}
	sorted := make([]time.Duration, len(samples))
	copy(sorted, samples)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })

	var sum time.Duration
	for _, d := range sorted {
		sum += d
	}
	at := func(p float64) time.Duration {
		idx := int(float64(len(sorted)-1) * p)
		if idx < 0 {
			idx = 0
		}
		if idx >= len(sorted) {
			idx = len(sorted) - 1
		}
		return sorted[idx]
	}
	return percentiles{
		Avg:  sum / time.Duration(len(sorted)),
		P50:  at(0.50),
		P90:  at(0.90),
		P95:  at(0.95),
		P99:  at(0.99),
		P999: at(0.999),
		Max:  sorted[len(sorted)-1],
	}
}

func ms(d time.Duration) string { return fmt.Sprintf("%.3fms", float64(d.Microseconds())/1000.0) }

// ---------- 主流程 ----------

func main() {
	var (
		addrs        string
		namespace    string
		service      string
		lbName       string
		qps          int
		concurrency  int
		duration     time.Duration
		warmup       time.Duration
		dialTO       time.Duration
		callTO       time.Duration
		sessionID    string
		sessionPref  string
		sessionPool  int
		sessionMode  string
		sessionTTL   uint
		replica      int
		connsPerAddr int
	)
	flag.StringVar(&addrs, "addr", "9.134.117.127:8085",
		"global-scheduler gRPC 地址，多个用逗号分隔（轮询打散到多实例）")
	flag.StringVar(&namespace, "namespace", "", "北极星命名空间（必填）")
	flag.StringVar(&service, "service", "", "北极星服务名（必填）")
	flag.StringVar(&lbName, "lb", "p2c", "负载均衡策略: wrr | p2c")
	flag.IntVar(&qps, "qps", 1000, "目标 QPS；0 表示不限速（并发模式，以 -concurrency 控制并发）")
	flag.IntVar(&concurrency, "concurrency", 64, "并发 worker 数；0 表示每请求一个 goroutine（不限制并发）")
	flag.DurationVar(&duration, "duration", 60*time.Second, "压测持续时间")
	flag.DurationVar(&warmup, "warmup", 3*time.Second, "预热时长（不计入统计）")
	flag.DurationVar(&dialTO, "dial-timeout", 5*time.Second, "gRPC 拨号超时")
	flag.DurationVar(&callTO, "call-timeout", 3*time.Second, "单次 Schedule 调用超时")
	flag.StringVar(&sessionID, "session-id", "", "固定 session_id（非空时所有请求复用同一会话）")
	flag.StringVar(&sessionPref, "session-prefix", "bench", "session_id 前缀（非固定模式时使用）")
	flag.IntVar(&sessionPool, "session-pool", 0, "会话池大小；>0 时从池中取会话（模拟多会话复用）")
	flag.StringVar(&sessionMode, "session-mode", "roundrobin", "会话池取用策略: roundrobin | random")
	flag.UintVar(&sessionTTL, "session-ttl", 30, "会话 TTL（秒）")
	flag.IntVar(&replica, "replica", 0, "副本数，0 表示不设置（服务端默认返回 1 个节点）")
	flag.IntVar(&connsPerAddr, "conns", 1, "每个地址建立的 gRPC 连接数（提高吞吐可加大）")
	flag.Parse()

	if namespace == "" || service == "" {
		flag.Usage()
		log.Fatal("namespace 和 service 参数必填")
	}

	lb := schedule.LoadBalanceType_GLOBAL_P2C
	if strings.EqualFold(lbName, "wrr") {
		lb = schedule.LoadBalanceType_GLOBAL_WRR
	} else if !strings.EqualFold(lbName, "p2c") {
		log.Fatalf("未知的 lb 策略: %s（可选 wrr / p2c）", lbName)
	}
	if connsPerAddr < 1 {
		connsPerAddr = 1
	}

	addrList := splitAddrs(addrs)
	clients, closers, err := dialAll(addrList, connsPerAddr, dialTO)
	if err != nil {
		log.Fatalf("建立连接失败: %v", err)
	}
	defer func() {
		for _, c := range closers {
			_ = c.Close()
		}
	}()

	if concurrency < 1 {
		concurrency = 1
	}

	printHeader(addrList, namespace, service, lb, qps, concurrency, duration, warmup,
		sessionModeDesc(sessionID, sessionPref, sessionPool), sessionTTL, replica, callTO)

	// 请求序号，用于生成 session_id
	var seq int64

	// ---------- 预热 ----------
	if warmup > 0 {
		fmt.Printf("\n[预热] 开始，持续 %v（不计入统计）...\n", warmup)
		warmStop := time.Now().Add(warmup)
		var wg sync.WaitGroup
		for i := 0; i < concurrency; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				for time.Now().Before(warmStop) {
					doCall(clients[idx%len(clients)], lb, namespace, service,
						sessionOf(sessionID, sessionPref, sessionPool, sessionMode,
							atomic.AddInt64(&seq, 1)), int64(sessionTTL), int32(replica),
						callTO, false)
				}
			}(i)
		}
		wg.Wait()
		fmt.Println("[预热] 结束")
	}

	// ---------- 正式压测 ----------
	stopCh := make(chan struct{})
	go printStats(stopCh)

	// 限速器：QPS 模式下所有 worker 共享一个 ticker
	var tick <-chan time.Time
	var ticker *time.Ticker
	if qps > 0 {
		ticker = time.NewTicker(time.Second / time.Duration(qps))
		tick = ticker.C
		defer ticker.Stop()
	}

	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			c := clients[idx%len(clients)]
			for {
				select {
				case <-stopCh:
					return
				default:
				}
				if tick != nil {
					select {
					case <-stopCh:
						return
					case <-tick:
					}
				}
				doCall(c, lb, namespace, service,
					sessionOf(sessionID, sessionPref, sessionPool, sessionMode,
						atomic.AddInt64(&seq, 1)), int64(sessionTTL), int32(replica),
					callTO, true)
			}
		}(i)
	}

	if duration > 0 {
		go func() {
			time.Sleep(duration)
			close(stopCh)
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)

	printFinalReport(elapsed, qps, concurrency)
}

// ---------- 调用与统计 ----------

// doCall 发起一次 Schedule 调用；stat=false 时（预热）不记录统计
func doCall(c schedule.ScheduleServiceClient, lb schedule.LoadBalanceType,
	namespace, service, sid string, ttl int64, replica int32,
	callTO time.Duration, stat bool) {
	req := &schedule.ScheduleRequest{
		Namespace:   namespace,
		Service:     service,
		Loadbalance: lb,
		Criteria: &schedule.LoadBalanceCriteria{
			SessionId:  sid,
			SessionTtl: ttl,
		},
	}
	if replica > 0 {
		req.Criteria.ReplicaCount = replica
	}

	t0 := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), callTO)
	resp, err := c.Schedule(ctx, req)
	lat := time.Since(t0)
	cancel()

	if !stat {
		return
	}

	atomic.AddInt64(&sentTotal, 1)
	latAll.add(lat)
	latWin.add(lat)

	if err != nil {
		atomic.AddInt64(&failedTotal, 1)
		incStrMap(&errDist, errKind(err))
		return
	}
	incUintMap(&codeDist, resp.GetCode())
	if nodes := resp.GetNodes(); len(nodes) > 0 {
		if nodes[0].GetReused() {
			atomic.AddInt64(&reusedTotal, 1)
		}
		incStrMap(&nodeDist, fmt.Sprintf("%s:%d", nodes[0].GetHost(), nodes[0].GetPort()))
	}
}

// errKind 把 gRPC 错误归一化，便于聚合
func errKind(err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, context.DeadlineExceeded.Error()):
		return "timeout(调用超时)"
	case strings.Contains(s, "context deadline exceeded"):
		return "timeout(调用超时)"
	case strings.Contains(s, "connection refused"):
		return "connection refused"
	case strings.Contains(s, "transport is closing"):
		return "transport closing"
	case strings.Contains(s, "Too many pings"):
		return "too many pings"
	default:
		// 截断超长错误信息，保留 gRPC code 段
		if i := strings.Index(s, "desc = "); i >= 0 && len(s) > i+7+60 {
			return s[:i+7+60] + "..."
		}
		return s
	}
}

// sessionOf 按策略生成 session_id
func sessionOf(fixed, prefix string, pool int, mode string, seq int64) string {
	if fixed != "" {
		return fixed
	}
	if pool > 0 {
		var idx int64
		if strings.EqualFold(mode, "random") {
			idx = rand.Int63n(int64(pool))
		} else {
			idx = seq % int64(pool)
		}
		return fmt.Sprintf("%s-%d", prefix, idx)
	}
	return fmt.Sprintf("%s-%d", prefix, seq)
}

// ---------- 输出 ----------

func printHeader(addrs []string, namespace, service string, lb schedule.LoadBalanceType,
	qps, concurrency int, duration, warmup time.Duration, sidDesc string,
	ttl uint, replica int, callTO time.Duration) {
	fmt.Println("========== Schedule 接口性能压测 ==========")
	fmt.Printf("服务器        : %s\n", strings.Join(addrs, ", "))
	fmt.Printf("目标          : %s/%s\n", namespace, service)
	fmt.Printf("负载均衡      : %s\n", lb.String())
	if qps > 0 {
		fmt.Printf("压测模型      : QPS 模式，目标 %d QPS，并发 worker=%d\n", qps, concurrency)
	} else {
		fmt.Printf("压测模型      : 并发模式（不限速），并发 worker=%d\n", concurrency)
	}
	fmt.Printf("持续时间      : %v（预热 %v 不计入统计）\n", duration, warmup)
	fmt.Printf("会话策略      : %s\n", sidDesc)
	fmt.Printf("会话 TTL      : %ds\n", ttl)
	fmt.Printf("副本数        : %d（0=不设置）\n", replica)
	fmt.Printf("调用超时      : %v\n", callTO)
	fmt.Println(strings.Repeat("=", 70))
	fmt.Println("每秒统计:  elapsed | sent/s | err/s | reused/s | avg | p99 | 累计")
}

// printStats 每秒打印一次窗口统计
func printStats(stopCh chan struct{}) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	start := time.Now()
	var lastSent, lastErr, lastReused int64
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			sent := atomic.LoadInt64(&sentTotal)
			errs := atomic.LoadInt64(&failedTotal)
			reused := atomic.LoadInt64(&reusedTotal)
			samples := latWin.drain()
			p := calcPercentiles(samples)
			fmt.Printf("[%7v] sent/s=%-7d err/s=%-5d reused/s=%-7d avg=%-9s p99=%-9s 累计 sent=%d err=%d\n",
				time.Since(start).Truncate(time.Second),
				sent-lastSent, errs-lastErr, reused-lastReused,
				ms(p.Avg), ms(p.P99), sent, errs)
			lastSent, lastErr, lastReused = sent, errs, reused
		}
	}
}

func printFinalReport(elapsed time.Duration, qps, concurrency int) {
	sent := atomic.LoadInt64(&sentTotal)
	failed := atomic.LoadInt64(&failedTotal)
	reused := atomic.LoadInt64(&reusedTotal)
	ok := sent - failed
	p := calcPercentiles(latAll.drain())

	fmt.Println()
	fmt.Println(strings.Repeat("=", 70))
	fmt.Println("========== 压测汇总 ==========")
	fmt.Printf("实际耗时      : %v\n", elapsed.Round(time.Millisecond))
	if qps > 0 {
		fmt.Printf("目标 QPS      : %d\n", qps)
	} else {
		fmt.Printf("并发 worker   : %d（不限速）\n", concurrency)
	}
	fmt.Printf("总请求数      : %d（成功 %d / 失败 %d）\n", sent, ok, failed)
	if sent > 0 {
		fmt.Printf("成功率        : %.2f%%\n", float64(ok)/float64(sent)*100)
		fmt.Printf("实际 QPS      : %.1f\n", float64(sent)/elapsed.Seconds())
		fmt.Printf("会话命中率    : %.2f%% （Reused=true %d / 成功 %d）\n",
			float64(reused)/float64(ok)*100, reused, ok)
	}
	fmt.Printf("采样样本数    : %d\n", latAll.count())

	fmt.Println("\n---------- 延迟分布 ----------")
	fmt.Printf("  avg  : %s\n", ms(p.Avg))
	fmt.Printf("  p50  : %s\n", ms(p.P50))
	fmt.Printf("  p90  : %s\n", ms(p.P90))
	fmt.Printf("  p95  : %s\n", ms(p.P95))
	fmt.Printf("  p99  : %s\n", ms(p.P99))
	fmt.Printf("  p999 : %s\n", ms(p.P999))
	fmt.Printf("  max  : %s\n", ms(p.Max))

	fmt.Println("\n---------- 响应码分布 ----------")
	codes := topN(&codeDist, 10)
	if len(codes) == 0 {
		fmt.Println("  (无)")
	}
	for _, c := range codes {
		fmt.Printf("  code=%s : %d\n", c.Key, c.Count)
	}

	fmt.Println("\n---------- 错误分布 ----------")
	errs := topN(&errDist, 10)
	if len(errs) == 0 {
		fmt.Println("  (无)")
	}
	for _, e := range errs {
		fmt.Printf("  %s : %d\n", e.Key, e.Count)
	}

	fmt.Println("\n---------- 节点分布 Top10 ----------")
	nodes := topN(&nodeDist, 10)
	if len(nodes) == 0 {
		fmt.Println("  (无)")
	}
	for _, n := range nodes {
		fmt.Printf("  %s : %d\n", n.Key, n.Count)
	}
	fmt.Println(strings.Repeat("=", 70))
	fmt.Println("压测结束")
}

// ---------- 连接 ----------

func splitAddrs(s string) []string {
	var out []string
	for _, a := range strings.Split(s, ",") {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

func dialAll(addrs []string, connsPerAddr int, dialTO time.Duration) ([]schedule.ScheduleServiceClient, []*grpc.ClientConn, error) {
	var clients []schedule.ScheduleServiceClient
	var conns []*grpc.ClientConn
	for _, a := range addrs {
		for i := 0; i < connsPerAddr; i++ {
			ctx, cancel := context.WithTimeout(context.Background(), dialTO)
			conn, err := grpc.DialContext(ctx, a,
				grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithBlock())
			cancel()
			if err != nil {
				for _, c := range conns {
					_ = c.Close()
				}
				return nil, nil, fmt.Errorf("连接 %s 失败: %w", a, err)
			}
			conns = append(conns, conn)
			clients = append(clients, schedule.NewScheduleServiceClient(conn))
		}
	}
	return clients, conns, nil
}

func sessionModeDesc(fixed, prefix string, pool int) string {
	if fixed != "" {
		return fmt.Sprintf("fixed（全部复用 %q）", fixed)
	}
	if pool > 0 {
		return fmt.Sprintf("pool（%d 个会话轮转/随机，前缀 %q）", pool, prefix)
	}
	return fmt.Sprintf("unique（每请求新会话，前缀 %q）", prefix)
}
