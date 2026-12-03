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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"git.woa.com/polaris/polaris-server-api/api/schedule"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// 上报实例配置：host 固定，端口每次上报在 [portMin, portMax] 范围内随机
const (
	fixedHost = "1.1.1.1"
	portMin   = uint32(9000)
	portMax   = uint32(15000)
	// successCode report 接口的成功返回码
	successCode = uint32(200000)
)

// stats 聚合压测过程中的原子计数器
type stats struct {
	total        int64 // 总请求数（包含失败）
	success      int64 // 成功请求数
	totalLatency int64 // 累计耗时（纳秒），用于计算平均耗时
	errLogged    int32 // 是否已打印过首个失败详情（避免刷屏）
}

func main() {
	var (
		serverAddr  string
		namespace   string
		service     string
		concurrency int
		duration    time.Duration
		dialTimeout time.Duration
		callTimeout time.Duration
	)
	flag.StringVar(&serverAddr, "addr", "9.134.117.127:8085", "global-scheduler gRPC 服务地址")
	flag.StringVar(&namespace, "namespace", "", "北极星命名空间（必填）")
	flag.StringVar(&service, "service", "", "北极星服务名（必填）")
	flag.IntVar(&concurrency, "concurrency", 50, "并发度（worker 数）")
	flag.DurationVar(&duration, "duration", 30*time.Second, "压测持续时间（0 表示无限）")
	flag.DurationVar(&dialTimeout, "dial-timeout", 5*time.Second, "gRPC 拨号超时")
	flag.DurationVar(&callTimeout, "call-timeout", 3*time.Second, "单次 Report 调用超时")
	flag.Parse()

	if namespace == "" || service == "" {
		flag.Usage()
		log.Fatalf("namespace 和 service 参数必填")
	}
	if concurrency <= 0 {
		log.Fatalf("concurrency 必须为正整数，当前=%d", concurrency)
	}

	// 建立单条 gRPC 长连接，所有 worker 共享（HTTP/2 多路复用）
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

	client := schedule.NewMetricsServiceClient(conn)

	fmt.Printf("已连接 %s, 目标: %s/%s, concurrency=%d, duration=%v\n",
		serverAddr, namespace, service, concurrency, duration)
	fmt.Printf("上报实例: %s, 随机端口范围: [%d, %d]\n", fixedHost, portMin, portMax)
	fmt.Println(strings.Repeat("=", 80))

	// 全局统计 & 停止信号
	st := &stats{}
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
		go func() {
			defer wg.Done()
			runWorker(stopCh, client, namespace, service, callTimeout, st)
		}()
	}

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
	fmt.Printf("Concurrency : %d\n", concurrency)
	fmt.Printf("Duration    : %v\n", totalDuration.Truncate(time.Millisecond))
	fmt.Printf("Total       : %d\n", total)
	fmt.Printf("Success     : %d\n", success)
	fmt.Printf("Error       : %d\n", total-success)
	fmt.Printf("AvgTotalQPS : %.2f\n", avgQPS)
	fmt.Printf("AvgOkQPS    : %.2f\n", avgSuccessQPS)
	fmt.Printf("AvgLatency  : %v\n", avgLatency.Truncate(time.Microsecond))
	fmt.Println("==============================")
}

// runWorker 单个 worker 的发送循环：不限速，调用返回立即发下一次
func runWorker(stopCh chan struct{}, client schedule.MetricsServiceClient,
	namespace, service string, callTimeout time.Duration, st *stats) {
	for {
		select {
		case <-stopCh:
			return
		default:
		}
		doReport(client, namespace, service, callTimeout, st)
	}
}

// doReport 发起一次 Report 调用，并更新统计
func doReport(client schedule.MetricsServiceClient,
	namespace, service string, callTimeout time.Duration, st *stats) {
	req := &schedule.MetricsReportRequest{
		Namespace: namespace,
		Service:   service,
		Nodes:     []*schedule.NodeMetrics{buildNode()},
	}

	callCtx, cancel := context.WithTimeout(context.Background(), callTimeout)
	start := time.Now()
	resp, err := client.Report(callCtx, req)
	cost := time.Since(start)
	cancel()

	atomic.AddInt64(&st.total, 1)
	atomic.AddInt64(&st.totalLatency, cost.Nanoseconds())
	if err == nil && resp.GetCode() == successCode {
		atomic.AddInt64(&st.success, 1)
		return
	}
	// 仅打印首次失败详情，便于排查
	if atomic.CompareAndSwapInt32(&st.errLogged, 0, 1) {
		if err != nil {
			fmt.Printf("[!] 首次失败: err=%v\n", err)
		} else {
			fmt.Printf("[!] 首次失败: code=%d info=%s\n", resp.GetCode(), resp.GetInfo())
		}
	}
}

// buildNode 构造上报实例，host 固定、端口每次随机，附带固定指标集
func buildNode() *schedule.NodeMetrics {
	return &schedule.NodeMetrics{
		Host: fixedHost,
		Port: randomPort(),
		Metrics: map[string]string{
			"kv_cache_usage_perc":  "0.32",
			"num_requests_running": "70",
			"num_requests_waiting": "20",
		},
		MetricTimeMs: time.Now().UnixMilli(),
	}
}

// randomPort 在 [portMin, portMax] 闭区间内随机返回一个端口
func randomPort() uint32 {
	return portMin + uint32(rand.Intn(int(portMax-portMin+1)))
}

// printStats 每秒打印一次：实际总 QPS、成功 QPS、平均耗时
func printStats(stopCh chan struct{}, done chan struct{}, st *stats, startTime time.Time) {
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
			elapsed := time.Since(startTime).Truncate(time.Second)
			fmt.Printf("[%v] qps(total)=%d qps(ok)=%d avgLatency=%v err=%d\n",
				elapsed, deltaTotal, deltaSuccess,
				avgLat.Truncate(time.Microsecond), deltaTotal-deltaSuccess)

			lastTotal = total
			lastSuccess = success
			lastLatency = latency
		}
	}
}
