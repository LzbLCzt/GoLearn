// Package common 提供 Session 模式验证脚本共用的 gRPC 客户端与断言工具。
package common

import (
	"context"
	"fmt"
	"sync"
	"time"

	"git.woa.com/polaris/polaris-server-api/api/schedule"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// 两台 global-scheduler 实例，共享同一个 sessionRedis
const (
	AddrA = "9.134.117.127:8085" // 服务器 A
	AddrB = "9.134.117.127:8090" // 服务器 B
)

// 全局默认参数，可由调用方覆盖
var (
	Namespace = "Test"
	Service   = "lzb_llm_test"
	CallTO    = 3 * time.Second
)

// Result 一次 Schedule 调用的结果摘要
type Result struct {
	Reused bool
	NodeId string
	Host   string
	Port   uint32
	Err    error
}

func (r Result) Node() string {
	return fmt.Sprintf("%s:%d", r.Host, r.Port)
}

func (r Result) Ok() bool { return r.Err == nil }

// Client 持有到多台服务器的连接
type Client struct {
	conns map[string]*grpc.ClientConn
}

// NewClient 建立到指定地址的连接
func NewClient(addrs ...string) (*Client, error) {
	c := &Client{conns: map[string]*grpc.ClientConn{}}
	for _, a := range addrs {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		conn, err := grpc.DialContext(ctx, a,
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithBlock())
		cancel()
		if err != nil {
			return nil, fmt.Errorf("连接 %s 失败: %w", a, err)
		}
		c.conns[a] = conn
	}
	return c, nil
}

func (c *Client) Close() {
	for _, conn := range c.conns {
		_ = conn.Close()
	}
}

// Call 向指定服务器发起一次 Schedule
func (c *Client) Call(addr, sid string, ttl int64) Result {
	conn, ok := c.conns[addr]
	if !ok {
		return Result{Err: fmt.Errorf("未知地址 %s", addr)}
	}
	client := schedule.NewScheduleServiceClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), CallTO)
	defer cancel()
	resp, err := client.Schedule(ctx, &schedule.ScheduleRequest{
		Namespace:   Namespace,
		Service:     Service,
		Loadbalance: schedule.LoadBalanceType_GLOBAL_P2C,
		Criteria:    &schedule.LoadBalanceCriteria{SessionId: sid, SessionTtl: ttl},
	})
	if err != nil {
		return Result{Err: err}
	}
	if nodes := resp.GetNodes(); len(nodes) > 0 {
		n := nodes[0]
		return Result{Reused: n.GetReused(), NodeId: n.GetId(), Host: n.GetHost(), Port: n.GetPort()}
	}
	return Result{Err: fmt.Errorf("返回节点为空 code=%d info=%s", resp.GetCode(), resp.GetInfo())}
}

// CallAt 阻塞到 t0 之后第 d 秒再发起调用，并打印结果
func (c *Client) CallAt(t0 time.Time, d time.Duration, label, addr, sid string, ttl int64) Result {
	SleepUntil(t0, d)
	r := c.Call(addr, sid, ttl)
	if r.Err != nil {
		fmt.Printf("  [T=%-6v] %-22s %-8s ERROR: %v\n", Elapsed(t0), label, ServerName(addr), r.Err)
		return r
	}
	fmt.Printf("  [T=%-6v] %-22s %-8s reused=%-5v host=%-10s node=%s\n",
		Elapsed(t0), label, ServerName(addr), r.Reused, r.Host, Short(r.NodeId))
	return r
}

// Batch 同一时刻并发发起 n 次调用
func (c *Client) Batch(addr, sid string, ttl int64, n int) []Result {
	results := make([]Result, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx] = c.Call(addr, sid, ttl)
		}(i)
	}
	close(start)
	wg.Wait()
	return results
}

// BatchAt 阻塞到 t0 之后第 d 秒再并发发起 n 次调用，并打印汇总
func (c *Client) BatchAt(t0 time.Time, d time.Duration, label, addr, sid string, ttl int64, n int) []Result {
	SleepUntil(t0, d)
	rs := c.Batch(addr, sid, ttl, n)
	reused, errs := CountReused(rs), CountErr(rs)
	dist := DistinctNodes(rs)
	fmt.Printf("  [T=%-6v] %-22s %-8s n=%d reused=%d err=%d 节点分布=%v\n",
		Elapsed(t0), label, ServerName(addr), n, reused, errs, dist)
	return rs
}

// ---------- 统计 ----------

func CountReused(rs []Result) int {
	n := 0
	for _, r := range rs {
		if r.Ok() && r.Reused {
			n++
		}
	}
	return n
}

func CountErr(rs []Result) int {
	n := 0
	for _, r := range rs {
		if !r.Ok() {
			n++
		}
	}
	return n
}

// DistinctNodes 按 host 统计节点分布
func DistinctNodes(rs []Result) map[string]int {
	m := map[string]int{}
	for _, r := range rs {
		if r.Ok() {
			m[r.Host]++
		}
	}
	return m
}

// AllSameNode 所有成功响应的节点 id 是否一致
func AllSameNode(rs []Result) (bool, string) {
	var first string
	for _, r := range rs {
		if !r.Ok() {
			continue
		}
		if first == "" {
			first = r.NodeId
			continue
		}
		if r.NodeId != first {
			return false, ""
		}
	}
	return first != "", first
}

// AllReused 所有成功响应是否全部 Reused=true
func AllReused(rs []Result) bool {
	ok := 0
	for _, r := range rs {
		if !r.Ok() {
			continue
		}
		ok++
		if !r.Reused {
			return false
		}
	}
	return ok > 0
}

// NoReused 所有成功响应是否全部 Reused=false
func NoReused(rs []Result) bool {
	ok := 0
	for _, r := range rs {
		if !r.Ok() {
			continue
		}
		ok++
		if r.Reused {
			return false
		}
	}
	return ok > 0
}

// ---------- 工具 ----------

func SleepUntil(t0 time.Time, d time.Duration) {
	if wait := time.Until(t0.Add(d)); wait > 0 {
		time.Sleep(wait)
	}
}

func Elapsed(t0 time.Time) time.Duration {
	return time.Since(t0).Round(100 * time.Millisecond)
}

func ServerName(addr string) string {
	if addr == AddrA {
		return "A(8085)"
	}
	return "B(8090)"
}

func Short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// Header 打印用例标题并返回时间基准 t0
func Header(no, title, sid string) time.Time {
	fmt.Printf("\n========== 用例 %s：%s ==========\n", no, title)
	fmt.Printf("sessionId = %s\n", Shorten(sid, 60))
	return time.Now()
}

func Shorten(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return fmt.Sprintf("%s...(len=%d)", s[:max], len(s))
}

func SidOf(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, time.Now().UnixMilli())
}

// Assert 打印断言结果，返回是否通过
func Assert(cond bool, format string, a ...interface{}) bool {
	msg := fmt.Sprintf(format, a...)
	if cond {
		fmt.Printf("  [PASS] %s\n", msg)
	} else {
		fmt.Printf("  [FAIL] %s\n", msg)
	}
	return cond
}
