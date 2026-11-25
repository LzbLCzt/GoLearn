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
	"log"
	"math/rand"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"git.woa.com/polaris/polaris-server-api/api/schedule"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// 固定常量
const (
	// rateLimitCode Schedule 接口限流返回码
	rateLimitCode = uint32(403006)
	// successCode Schedule 接口成功返回码
	successCode = uint32(200000)
	// sessionIDPrefix 构造 session_id 的固定前缀
	sessionIDPrefix = "session-"
)

// stats 聚合压测过程中的原子计数器
type stats struct {
	total        int64  // 总请求数（包含失败/限流）
	success      int64  // 成功请求数（code=200000）
	rateLimit    int64  // 被限流请求数（code=403006）
	totalLatency int64  // 累计耗时（纳秒），用于计算平均耗时
	errLogged    int32  // 是否已打印过首个失败详情（避免刷屏）
	lastFanout   uint32 // 最近一次收到的 fanout_count
}

func main() {
	var (
		serverAddr    string
		namespace     string
		service       string
		concurrency   int
		poolSize      int
		sessionNumber int
		duration      time.Duration
		dialTimeout   time.Duration
		callTimeout   time.Duration
	)
	flag.StringVar(&serverAddr, "addr", "9.134.117.127:8085", "global-scheduler gRPC 服务地址")
	flag.StringVar(&namespace, "namespace", "", "北极星命名空间（必填）")
	flag.StringVar(&service, "service", "", "北极星服务名（必填）")
	flag.IntVar(&concurrency, "concurrency", 50, "并发度（worker 数）")
	flag.IntVar(&poolSize, "pool-size", 1, "gRPC 连接池大小（预建连接数）")
	flag.IntVar(&sessionNumber, "session-number", 0, "会话数量（随机 session_id 范围）")
	flag.DurationVar(&duration, "duration", 30*time.Second, "压测持续时间（0 表示无限）")
	flag.DurationVar(&dialTimeout, "dial-timeout", 5*time.Second, "gRPC 拨号超时")
	flag.DurationVar(&callTimeout, "call-timeout", 3*time.Second, "单次 Schedule 调用超时")
	flag.Parse()

	if namespace == "" || service == "" {
		flag.Usage()
		log.Fatalf("namespace 和 service 参数必填")
	}
	if concurrency <= 0 {
		log.Fatalf("concurrency 必须为正整数，当前=%d", concurrency)
	}
	if poolSize <= 0 {
		log.Fatalf("pool-size 必须为正整数，当前=%d", poolSize)
	}

	// 预建 poolSize 条 gRPC 连接，每次请求随机选一条使用
	conns := make([]*grpc.ClientConn, 0, poolSize)
	clients := make([]schedule.ScheduleServiceClient, 0, poolSize)
	for i := 0; i < poolSize; i++ {
		dialCtx, dialCancel := context.WithTimeout(context.Background(), dialTimeout)
		conn, err := grpc.DialContext(dialCtx, serverAddr,
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithBlock(),
		)
		dialCancel()
		if err != nil {
			for _, c := range conns {
				_ = c.Close()
			}
			log.Fatalf("连接服务器 %s 失败（第 %d 条）: %v", serverAddr, i+1, err)
		}
		conns = append(conns, conn)
		clients = append(clients, schedule.NewScheduleServiceClient(conn))
	}
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()

	fmt.Printf("已连接 %s, 目标: %s/%s, concurrency=%d, poolSize=%d, sessionNumber=%d, duration=%v\n",
		serverAddr, namespace, service, concurrency, poolSize, sessionNumber, duration)
	fmt.Println(strings.Repeat("=", 80))

	// 全局统计 & 停止信号
	st := &stats{lastFanout: 1}
	stopCh := make(chan struct{})

	// duration 到期关闭 stopCh
	if duration > 0 {
		go func() {
			time.Sleep(duration)
			close(stopCh)
		}()
	}

	// 启动统计打印协程
	printDone := make(chan struct{})
	startTime := time.Now()
	go printStats(stopCh, printDone, st, startTime)

	// 启动 concurrency 个 worker
	var wg sync.WaitGroup
	wg.Add(concurrency)
	for i := 0; i < concurrency; i++ {
		idx := i
		go func() {
			defer wg.Done()
			runWorker(stopCh, clients, idx, namespace, service, callTimeout, sessionNumber, st)
		}()
	}

	wg.Wait()
	<-printDone

	// 汇总
	totalDuration := time.Since(startTime)
	total := atomic.LoadInt64(&st.total)
	success := atomic.LoadInt64(&st.success)
	rateLimit := atomic.LoadInt64(&st.rateLimit)
	totalLat := atomic.LoadInt64(&st.totalLatency)
	avgLatency := time.Duration(0)
	if total > 0 {
		avgLatency = time.Duration(totalLat / total)
	}
	avgQPS := float64(total) / totalDuration.Seconds()
	avgSuccessQPS := float64(success) / totalDuration.Seconds()

	fmt.Println(strings.Repeat("=", 80))
	fmt.Println("========== 压测汇总 ==========")
	fmt.Printf("Concurrency : %d\n", concurrency)
	fmt.Printf("Duration    : %v\n", totalDuration.Truncate(time.Millisecond))
	fmt.Printf("Total       : %d\n", total)
	fmt.Printf("Success     : %d\n", success)
	fmt.Printf("RateLimit   : %d\n", rateLimit)
	fmt.Printf("Error       : %d\n", total-success-rateLimit)
	fmt.Printf("LastFanout  : %d\n", atomic.LoadUint32(&st.lastFanout))
	fmt.Printf("AvgTotalQPS : %.2f\n", avgQPS)
	fmt.Printf("AvgOkQPS    : %.2f\n", avgSuccessQPS)
	fmt.Printf("AvgLatency  : %v\n", avgLatency.Truncate(time.Microsecond))
	fmt.Println("==============================")
}

// runWorker 单个 worker 的发送循环：不限速，调用返回立即发下一次
// workerIdx 用于按取模方式从连接池选一条固定的 client，保证每条连接负载均匀
func runWorker(stopCh chan struct{}, clients []schedule.ScheduleServiceClient, workerIdx int,
	namespace, service string, callTimeout time.Duration, sessionNumber int, st *stats) {
	// 每个 worker 使用独立随机源，避免全局锁竞争
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	// 按 workerIdx 取模绑定一条连接的 client
	client := clients[workerIdx%len(clients)]
	for {
		select {
		case <-stopCh:
			return
		default:
		}
		doSchedule(client, namespace, service, callTimeout, sessionNumber, rng, st)
	}
}

// doSchedule 发起一次 Schedule 调用，并更新统计
func doSchedule(client schedule.ScheduleServiceClient,
	namespace, service string, callTimeout time.Duration,
	sessionNumber int, rng *rand.Rand, st *stats) {
	req := &schedule.ScheduleRequest{
		Namespace:   namespace,
		Service:     service,
		Loadbalance: schedule.LoadBalanceType_GLOBAL_P2C,
	}
	if sessionNumber > 0 {
		req.Criteria = &schedule.LoadBalanceCriteria{
			SessionId: sessionIDPrefix + strconv.Itoa(rng.Intn(sessionNumber)),
		}
	}

	callCtx, cancel := context.WithTimeout(context.Background(), callTimeout)
	start := time.Now()
	resp, err := client.Schedule(callCtx, req)
	cost := time.Since(start)
	cancel()

	atomic.AddInt64(&st.total, 1)
	atomic.AddInt64(&st.totalLatency, cost.Nanoseconds())

	if err != nil {
		logFirstErr(st, fmt.Sprintf("err=%v", err))
		return
	}

	// 更新 fanout（成功和限流响应都可能携带 BackPressure）
	if bp := resp.GetBackPressure(); bp != nil {
		fc := bp.GetFanoutCount()
		old := atomic.SwapUint32(&st.lastFanout, fc)
		if old != fc {
			fmt.Printf("  >> fanout 变更: %d → %d (enabled=%v, reason=%s)\n",
				old, fc, bp.GetEnabled(), bp.GetReason())
		}
	}

	switch resp.GetCode() {
	case successCode:
		atomic.AddInt64(&st.success, 1)
	case rateLimitCode:
		atomic.AddInt64(&st.rateLimit, 1)
	default:
		logFirstErr(st, fmt.Sprintf("code=%d info=%s", resp.GetCode(), resp.GetInfo()))
	}
}

// logFirstErr 仅打印首次失败详情，避免刷屏
func logFirstErr(st *stats, detail string) {
	if atomic.CompareAndSwapInt32(&st.errLogged, 0, 1) {
		fmt.Printf("[!] 首次失败: %s\n", detail)
	}
}

// printStats 每秒打印一次：实际总 QPS、成功 QPS、限流数、平均耗时、当前 fanout
func printStats(stopCh chan struct{}, done chan struct{}, st *stats, startTime time.Time) {
	defer close(done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	var lastTotal, lastSuccess, lastRateLimit, lastLatency int64
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			total := atomic.LoadInt64(&st.total)
			success := atomic.LoadInt64(&st.success)
			rl := atomic.LoadInt64(&st.rateLimit)
			latency := atomic.LoadInt64(&st.totalLatency)
			fanout := atomic.LoadUint32(&st.lastFanout)

			deltaTotal := total - lastTotal
			deltaSuccess := success - lastSuccess
			deltaRL := rl - lastRateLimit
			deltaLatency := latency - lastLatency

			avgLat := time.Duration(0)
			if deltaTotal > 0 {
				avgLat = time.Duration(deltaLatency / deltaTotal)
			}
			elapsed := time.Since(startTime).Truncate(time.Second)
			fmt.Printf("[%v] qps(total)=%d qps(ok)=%d rateLimit=%d err=%d avgLatency=%v fanout=%d\n",
				elapsed, deltaTotal, deltaSuccess, deltaRL,
				deltaTotal-deltaSuccess-deltaRL,
				avgLat.Truncate(time.Microsecond), fanout)

			lastTotal = total
			lastSuccess = success
			lastRateLimit = rl
			lastLatency = latency
		}
	}
}
