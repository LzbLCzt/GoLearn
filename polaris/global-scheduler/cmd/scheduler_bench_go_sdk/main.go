// Tencent is pleased to support the open source community by making Polaris available.
//
// Copyright (C) 2026 THL A29 Limited, a Tencent company. All rights reserved.
//
// Licensed under the BSD 3-Clause License (the "License");
// you may not use this file except in compliance with the License.

package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"git.woa.com/polaris/polaris-go/v2/api"
	schedule "git.woa.com/polaris/polaris-schedule-go"
)

// sessionIDPrefix 构造 session_id 的固定前缀
const sessionIDPrefix = "session2-"

// stats 聚合压测过程中的原子计数器
type stats struct {
	total        int64 // 总请求数（包含失败）
	success      int64 // 成功请求数（err=nil 且有实例返回）
	totalLatency int64 // 累计耗时（纳秒）
	errLogged    int32 // 是否已打印过首个失败详情（避免刷屏）

	// IP:Port 命中计数（并发写入，使用 mu 保护）
	mu        sync.Mutex
	hostStats map[string]int64
}

func (s *stats) incHost(hostPort string) {
	s.mu.Lock()
	s.hostStats[hostPort]++
	s.mu.Unlock()
}

func main() {
	var (
		serverAddr    string
		namespace     string
		service       string
		targetQPS     int
		sessionNumber int
		duration      time.Duration
		callTimeout   time.Duration
	)
	flag.StringVar(&serverAddr, "addr", "9.141.64.64:8081", "polaris-discover 服务地址")
	flag.StringVar(&namespace, "namespace", "", "北极星命名空间（必填）")
	flag.StringVar(&service, "service", "", "北极星服务名（必填）")
	flag.IntVar(&targetQPS, "target-qps", 100, "目标 QPS（每秒发送的请求数）")
	flag.IntVar(&sessionNumber, "session-number", 0, "会话数量（随机 session_id 范围，0 表示不设置 HashKey）")
	flag.DurationVar(&duration, "duration", 30*time.Second, "压测持续时间（0 表示无限）")
	flag.DurationVar(&callTimeout, "call-timeout", 3*time.Second, "单次 GetOneInstance 调用超时")
	flag.Parse()

	if namespace == "" || service == "" {
		flag.Usage()
		log.Fatalf("namespace 和 service 参数必填")
	}
	if targetQPS <= 0 {
		log.Fatalf("target-qps 必须为正整数，当前=%d", targetQPS)
	}

	// 初始化全局单例 ScheduleConsumer
	cfg := api.NewConfiguration()
	cfg.GetGlobal().GetServerConnector().SetAddresses([]string{serverAddr})
	consumer, err := schedule.NewScheduleConsumerByConfig(cfg)
	if err != nil {
		log.Fatalf("初始化 ScheduleConsumer 失败: %v", err)
	}
	defer consumer.Destroy()

	fmt.Printf("已连接 %s, 目标: %s/%s, targetQPS=%d, sessionNumber=%d, duration=%v\n",
		serverAddr, namespace, service, targetQPS, sessionNumber, duration)
	fmt.Println(strings.Repeat("=", 80))

	st := &stats{hostStats: make(map[string]int64, 1024)}
	stopCh := make(chan struct{})

	// duration 到期关闭 stopCh
	if duration > 0 {
		go func() {
			time.Sleep(duration)
			close(stopCh)
		}()
	}

	startTime := time.Now()

	// 当前目标 QPS 和对应 interval（运行时可被控制台输入动态修改）
	var currentQPS atomic.Int64
	var currentIntervalNs atomic.Int64
	currentQPS.Store(int64(targetQPS))
	currentIntervalNs.Store(int64(time.Second) / int64(targetQPS))

	// 启动每秒统计打印协程
	printDone := make(chan struct{})
	go printStats(stopCh, printDone, st, startTime, &currentQPS)

	// 启动 stdin 读取协程，支持运行时输入新 QPS
	go readStdinQPS(stopCh, &currentQPS, &currentIntervalNs)

	fmt.Println("[提示] 运行中可直接输入数字 + 回车来调整目标 QPS（例如：800）")

	// 按 targetQPS 节流发送：每 interval 触发一次，并发起协程调用（避免单协程被 RT 阻塞）
	ticker := time.NewTicker(time.Duration(currentIntervalNs.Load()))
	defer ticker.Stop()
	lastIntervalNs := currentIntervalNs.Load()

	// 每个 worker 使用独立随机源，避免全局锁竞争；这里 ticker 单协程调度，复用一个 rng 即可
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	var wg sync.WaitGroup
LOOP:
	for {
		select {
		case <-stopCh:
			break LOOP
		case <-ticker.C:
			// 检测 QPS 是否被动态修改，若有则 Reset ticker
			if cur := currentIntervalNs.Load(); cur != lastIntervalNs {
				ticker.Reset(time.Duration(cur))
				lastIntervalNs = cur
			}
			seed := rng.Int63()
			wg.Add(1)
			go func(s int64) {
				defer wg.Done()
				r := rand.New(rand.NewSource(s))
				doGetOneInstance(consumer, namespace, service, callTimeout, sessionNumber, r, st)
			}(seed)
		}
	}

	// 等待所有在飞请求结束
	wg.Wait()
	<-printDone

	// 汇总
	totalDuration := time.Since(startTime)
	total := atomic.LoadInt64(&st.total)
	success := atomic.LoadInt64(&st.success)
	totalLat := atomic.LoadInt64(&st.totalLatency)
	avgLatency := time.Duration(0)
	if total > 0 {
		avgLatency = time.Duration(totalLat / total)
	}
	avgQPS := float64(total) / totalDuration.Seconds()
	avgSuccessQPS := float64(success) / totalDuration.Seconds()

	fmt.Println(strings.Repeat("=", 80))
	fmt.Println("========== 压测汇总 ==========")
	fmt.Printf("TargetQPS   : %d\n", targetQPS)
	fmt.Printf("Duration    : %v\n", totalDuration.Truncate(time.Millisecond))
	fmt.Printf("Total       : %d\n", total)
	fmt.Printf("Success     : %d\n", success)
	fmt.Printf("Error       : %d\n", total-success)
	fmt.Printf("AvgTotalQPS : %.2f\n", avgQPS)
	fmt.Printf("AvgOkQPS    : %.2f\n", avgSuccessQPS)
	fmt.Printf("AvgLatency  : %v\n", avgLatency.Truncate(time.Microsecond))
	fmt.Println("==============================")

	printHostDistribution(st)
}

// doGetOneInstance 发起一次 GetOneInstance 调用，并更新统计
func doGetOneInstance(consumer api.ConsumerAPI,
	namespace, service string, callTimeout time.Duration,
	sessionNumber int, rng *rand.Rand, st *stats) {
	req := &api.GetOneInstanceRequest{}
	req.Namespace = namespace
	req.Service = service
	req.SetTimeout(callTimeout)
	if sessionNumber > 0 {
		req.HashKey = []byte(sessionIDPrefix + strconv.Itoa(rng.Intn(sessionNumber)))
	}

	start := time.Now()
	resp, err := consumer.GetOneInstance(req)
	cost := time.Since(start)

	atomic.AddInt64(&st.total, 1)
	atomic.AddInt64(&st.totalLatency, cost.Nanoseconds())

	if err != nil {
		logFirstErr(st, fmt.Sprintf("err=%v", err))
		return
	}
	instances := resp.GetInstances()
	if len(instances) == 0 {
		logFirstErr(st, "empty instances")
		return
	}

	inst := instances[0]
	hostPort := inst.GetHost() + ":" + strconv.Itoa(int(inst.GetPort()))
	st.incHost(hostPort)
	atomic.AddInt64(&st.success, 1)
}

// printStats 每秒打印一次：实际总 QPS、成功 QPS、当前秒平均耗时、当前目标 QPS
func printStats(stopCh chan struct{}, done chan struct{}, st *stats, startTime time.Time, curQPS *atomic.Int64) {
	defer close(done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	var lastTotal, lastSuccess, lastLatency int64
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			total := atomic.LoadInt64(&st.total)
			success := atomic.LoadInt64(&st.success)
			latency := atomic.LoadInt64(&st.totalLatency)

			deltaTotal := total - lastTotal
			deltaSuccess := success - lastSuccess
			deltaLatency := latency - lastLatency

			avgLat := time.Duration(0)
			if deltaTotal > 0 {
				avgLat = time.Duration(deltaLatency / deltaTotal)
			}
			fmt.Printf("[当前时间: %s] targetQPS=%d qps(total)=%d qps(ok)=%d err=%d avgLatency=%v\n",
				time.Now().Format("2006-01-02 15:04:05"), curQPS.Load(), deltaTotal, deltaSuccess, deltaTotal-deltaSuccess,
				avgLat.Truncate(time.Microsecond))
			// 打印当前时间

			lastTotal = total
			lastSuccess = success
			lastLatency = latency
		}
	}
}

// readStdinQPS 读取控制台输入，解析为新的目标 QPS 并原子更新 interval
func readStdinQPS(stopCh chan struct{}, curQPS *atomic.Int64, curIntervalNs *atomic.Int64) {
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		select {
		case <-stopCh:
			return
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		newQPS, err := strconv.Atoi(line)
		if err != nil || newQPS <= 0 {
			fmt.Printf("[!] 无效输入 %q，请输入正整数（例如：800）\n", line)
			continue
		}
		old := curQPS.Swap(int64(newQPS))
		curIntervalNs.Store(int64(time.Second) / int64(newQPS))
		fmt.Printf(">>> targetQPS 已调整: %d → %d\n", old, newQPS)
	}
}

// logFirstErr 仅打印首次失败详情，避免刷屏
func logFirstErr(st *stats, detail string) {
	if atomic.CompareAndSwapInt32(&st.errLogged, 0, 1) {
		fmt.Printf("[!] 首次失败: %s\n", detail)
	}
}

// printHostDistribution 打印所有命中的 IP:Port 及其调用次数（按次数倒序）
func printHostDistribution(st *stats) {
	st.mu.Lock()
	defer st.mu.Unlock()

	fmt.Println()
	fmt.Printf("========== IP:Port 分布（共 %d 个实例被命中）==========\n", len(st.hostStats))
	type kv struct {
		host  string
		count int64
	}
	list := make([]kv, 0, len(st.hostStats))
	for h, c := range st.hostStats {
		list = append(list, kv{h, c})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].count > list[j].count })
	for _, item := range list {
		fmt.Printf("  %-25s  %d\n", item.host, item.count)
	}
	fmt.Println("==================================================")
}
