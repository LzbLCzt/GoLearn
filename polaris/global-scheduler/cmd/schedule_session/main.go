package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"git.woa.com/polaris/polaris-server-api/api/schedule"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// 两台 global-scheduler 实例，共享同一个 sessionRedis
const (
	addrA = "9.134.117.127:8085" // 服务器 A
	addrB = "9.134.117.127:8090" // 服务器 B
)

var (
	namespace string
	service   string
	onlyCase  string
	callTO    time.Duration
	fixedSid  string
	logBase   int       // 用例开始前 dev-server 日志行数，用于增量统计
	debugLog  bool      // 是否打印日志统计调试信息
	srvBase   time.Time // 基准：服务器日志末行时间戳（服务器本地时间）
	locBase   time.Time // 基准：与 srvBase 同一时刻的本机时间
)

var connA, connB *grpc.ClientConn

func main() {
	flag.StringVar(&namespace, "namespace", "Test", "北极星命名空间")
	flag.StringVar(&service, "service", "lzb_llm_test", "北极星服务名")
	flag.StringVar(&onlyCase, "case", "", "只执行指定用例，如 1 / 1,2,5；为空则全部执行")
	flag.StringVar(&fixedSid, "sid", "", "固定 sessionId（用于 Redis monitor 精确过滤）")
	flag.BoolVar(&debugLog, "debug", false, "打印日志统计调试信息")
	flag.DurationVar(&callTO, "call-timeout", 3*time.Second, "单次 Schedule 调用超时")
	flag.Parse()

	var err error
	connA, err = dial(addrA)
	if err != nil {
		log.Fatalf("连接服务器 A(%s) 失败: %v", addrA, err)
	}
	defer connA.Close()
	connB, err = dial(addrB)
	if err != nil {
		log.Fatalf("连接服务器 B(%s) 失败: %v", addrB, err)
	}
	defer connB.Close()

	cases := map[string]func(){
		"1": case1CoolDownNoRenew,
		"2": case2RenewEveryFiveSec,
		"3": case3CrossServerRedisHit,
		"5": case5ConcurrentRenewOnce,
	}

	want := []string{"1", "2", "3", "5"}
	if onlyCase != "" {
		want = strings.Split(onlyCase, ",")
	}

	for _, c := range want {
		fn, ok := cases[strings.TrimSpace(c)]
		if !ok {
			fmt.Printf("\n[skip] 用例 %s 无脚本实现（需人工干预或不可自动化）\n", c)
			continue
		}
		fn()
	}
}

func dial(addr string) (*grpc.ClientConn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return grpc.DialContext(ctx, addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithBlock(),
	)
}

// ---------- 基础调用 ----------

// call 向指定服务器发起一次 Schedule，返回结果摘要
func call(addr, sessionId string) (reused bool, nodeId string, err error) {
	var conn *grpc.ClientConn
	switch addr {
	case addrA:
		conn = connA
	case addrB:
		conn = connB
	default:
		return false, "", fmt.Errorf("未知地址 %s", addr)
	}
	client := schedule.NewScheduleServiceClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), callTO)
	defer cancel()
	resp, cerr := client.Schedule(ctx, &schedule.ScheduleRequest{
		Namespace:   namespace,
		Service:     service,
		Loadbalance: schedule.LoadBalanceType_GLOBAL_P2C,
		Criteria:    &schedule.LoadBalanceCriteria{SessionId: sessionId, SessionTtl: 30},
	})
	if cerr != nil {
		return false, "", cerr
	}
	if nodes := resp.GetNodes(); len(nodes) > 0 {
		return nodes[0].GetReused(), nodes[0].GetId(), nil
	}
	return false, "", fmt.Errorf("返回节点为空, code=%d info=%s", resp.GetCode(), resp.GetInfo())
}

// serverName 便于阅读
func serverName(addr string) string {
	if addr == addrA {
		return "A(8085)"
	}
	return "B(8090)"
}

// at 阻塞到 t0 之后的第 d 秒
func at(t0 time.Time, d time.Duration, label, addr, sid string) (bool, string) {
	target := t0.Add(d)
	if wait := time.Until(target); wait > 0 {
		time.Sleep(wait)
	}
	reused, nodeId, err := call(addr, sid)
	elapsed := time.Since(t0).Round(100 * time.Millisecond)
	if err != nil {
		fmt.Printf("  [T=%-6v] %s  %-8s  ERROR: %v\n", elapsed, label, serverName(addr), err)
		return false, ""
	}
	fmt.Printf("  [T=%-6v] %s  %-8s  reused=%-5v node=%s\n", elapsed, label, serverName(addr), reused, short(nodeId))
	return reused, nodeId
}

func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func header(no, title, sid string) time.Time {
	fmt.Printf("\n========== 用例 %s：%s ==========\n", no, title)
	fmt.Printf("sessionId = %s   （用于日志过滤）\n", sid)
	return time.Now()
}

func sidOf(prefix string) string {
	if fixedSid != "" {
		return fixedSid
	}
	return fmt.Sprintf("%s-%d", prefix, time.Now().UnixMilli())
}

// ---------- 日志统计 ----------

// renewLogCountByTime 统计落在 [from, to] 时间窗内的续期日志条数。
// 时钟换算采用相对基准：在 markLogBase 时同时记录服务器日志末行时间戳 srvBase 与本机时间 locBase，
// 之后任意本机时刻 t 对应的服务器日志时间 = srvBase + (t - locBase)。
// 这样不依赖时区解析，避免绝对时间直接比较带来的时区偏差。
func renewLogCountByTime(from, to time.Time) int {
	if srvBase.IsZero() || locBase.IsZero() {
		return -1
	}
	lo := srvBase.Add(from.Sub(locBase)).Format("2006-01-02T15:04:05.000000")
	hi := srvBase.Add(to.Sub(locBase)).Format("2006-01-02T15:04:05.000000")

	cmd := fmt.Sprintf(
		"tail -n +%d /root/polaris-service/log/polaris-global-scheduler.log "+
			"| grep 'tryRenew SetSession success' | cut -f1",
		logBase+1)
	out, err := exec.Command("ssh", "-o", "ConnectTimeout=10", "dev-server", cmd).Output()
	if err != nil {
		return -1
	}
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		ts := strings.TrimSuffix(line, "Z")
		if ts >= lo && ts <= hi {
			n++
		}
	}
	if debugLog {
		fmt.Printf("  [debug] 窗口 lo=%s hi=%s 命中=%d\n", lo, hi, n)
	}
	return n
}

// renewLogCountInRange 统计 dev-server 日志中 [from, to) 行区间内的续期日志条数
func renewLogCountInRange(from, to int) int {
	if to <= from {
		return 0
	}
	cmd := fmt.Sprintf("tail -n +%d /root/polaris-service/log/polaris-global-scheduler.log | head -n %d | grep -c 'tryRenew SetSession success' || true",
		from+1, to-from)
	out, err := exec.Command("ssh", "-o", "ConnectTimeout=10", "dev-server", cmd).Output()
	if err != nil {
		return -1
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return -1
	}
	return n
}

// renewLogCount 统计 from 行之后到日志末尾的续期日志条数
func renewLogCount(from int) int {
	return renewLogCountInRange(from, logLines())
}

// logLines 获取 dev-server 当前日志总行数（先等待日志异步落盘）
func logLines() int {
	time.Sleep(500 * time.Millisecond)
	out, err := exec.Command("ssh", "-o", "ConnectTimeout=10", "dev-server",
		"wc -l < /root/polaris-service/log/polaris-global-scheduler.log").Output()
	if err != nil {
		return -1
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return -1
	}
	return n
}

// markLogBase 记录当前日志行数与时钟基准，作为后续统计基线
func markLogBase() {
	// 先取服务器日志末行时间戳，再取本机时间，两者尽量接近
	lastLineBytes, err := exec.Command("ssh", "-o", "ConnectTimeout=10", "dev-server",
		"tail -1 /root/polaris-service/log/polaris-global-scheduler.log | cut -f1").Output()
	if err == nil {
		raw := strings.TrimSuffix(strings.TrimSpace(string(lastLineBytes)), "Z")
		if ts, perr := time.Parse("2006-01-02T15:04:05.000000", raw); perr == nil {
			srvBase = ts
			locBase = time.Now()
		}
	}
	logBase = logLines()
}

// assertEq 断言并打印结果，返回是否通过
func assertEq(cond bool, format string, a ...interface{}) bool {
	msg := fmt.Sprintf(format, a...)
	if cond {
		fmt.Printf("  [PASS] %s\n", msg)
	} else {
		fmt.Printf("  [FAIL] %s\n", msg)
	}
	return cond
}

// ---------- 用例 1 ----------

// case1 冷却窗口内不续期：T=0 建会话，T=1/2/3 命中本地缓存不续期，T=31 超过 TTL 失效重算
func case1CoolDownNoRenew() {
	sid := sidOf("c1-cooldown")
	t0 := header("1", "验证冷却窗口内不续期（TTL=30s，冷却=4s）", sid)
	markLogBase()

	fmt.Println("  步骤：T=0s 首次建会话；T=1s/2s/3s 命中本地缓存；T=31s 应已过 TTL 失效重算")

	r0, _ := at(t0, 0, "T=0s  首次请求", addrA, sid)
	r1, _ := at(t0, 1*time.Second, "T=1s  第2次", addrA, sid)
	r2, _ := at(t0, 2*time.Second, "T=2s  第3次", addrA, sid)
	r3, _ := at(t0, 3*time.Second, "T=3s  第4次", addrA, sid)
	r31, _ := at(t0, 31*time.Second, "T=31s 第5次", addrA, sid)

	fmt.Println("  断言：")
	ok := true
	ok = assertEq(!r0, "T=0s 首次请求 Reused=false（走 delegate 重算），实际 reused=%v", r0) && ok
	ok = assertEq(r1 && r2 && r3, "T=1s/2s/3s 均命中缓存 Reused=true，实际 %v/%v/%v", r1, r2, r3) && ok
	ok = assertEq(!r31, "T=31s 已过 TTL 且未续期，应失效重算 Reused=false，实际 reused=%v", r31) && ok

	renewN := renewLogCount(logBase)
	ok = assertEq(renewN == 0, "全程续期日志应为 0 条（T=1/2/3s 均在 4s 冷却内），实际 %d 条", renewN) && ok

	if ok {
		fmt.Println("  => 用例 1 通过：冷却窗口内未续期，会话在 TTL 后自然失效")
	} else {
		fmt.Println("  => 用例 1 未通过，停止后续用例")
		log.Fatal("用例 1 失败")
	}
}

// ---------- 用例 2 ----------

// case2 每 5s 请求一次共 20 次，每次都过 4s 冷却，应持续续期，会话永不过期
func case2RenewEveryFiveSec() {
	sid := sidOf("c2-renew5s")
	t0 := header("2", "验证超过冷却窗口触发续期（每 5s 一次，共 20 次）", sid)
	markLogBase()

	fmt.Println("  步骤：T=0s 首次建会话；T=5s 起每 5s 请求一次，共 20 次（至 T=100s，跨越 3 个 TTL 周期）")

	first, _ := at(t0, 0, "T=0s   首次请求", addrA, sid)
	allReused := true
	for i := 1; i <= 20; i++ {
		d := time.Duration(i*5) * time.Second
		reused, _ := at(t0, d, fmt.Sprintf("T=%-4ds 第%d次", i*5, i+1), addrA, sid)
		if !reused {
			allReused = false
		}
	}

	fmt.Println("  断言：")
	ok := true
	ok = assertEq(!first, "T=0s 首次请求 Reused=false，实际 reused=%v", first) && ok
	ok = assertEq(allReused, "后续 20 次请求全部 Reused=true（持续续期，会话未过期），实际存在 false=%v", !allReused) && ok

	renewN := renewLogCount(logBase)
	ok = assertEq(renewN == 20, "续期日志应为 20 条（每次间隔 5s > 4s 冷却，各续期一次），实际 %d 条", renewN) && ok

	if ok {
		fmt.Println("  => 用例 2 通过：每 5s 请求稳定续期，跨越 3 个 30s TTL 周期仍未失效")
	} else {
		fmt.Println("  => 用例 2 未通过")
		log.Fatal("用例 2 失败")
	}
}

// ---------- 用例 3 ----------

// case3 跨服务器：A 建会话写 Redis，B 本地无缓存走 Redis 命中（不续期），B 再次请求才续期
func case3CrossServerRedisHit() {
	sid := sidOf("c3-cross")
	t0 := header("3", "验证 Redis 命中路径不续期、下一次请求才续期", sid)
	markLogBase()

	fmt.Println("  步骤：T=0s 打 A 建会话；T=5s 打 B（Redis 命中，不续期）；T=8s 打 B（本地命中，触发续期）；T=37s 打 B")

	r0, _ := at(t0, 0, "T=0s  服务器A 首次", addrA, sid)
	r5, _ := at(t0, 5*time.Second, "T=5s  服务器B Redis命中", addrB, sid)
	// 分段：记录 T=5s（Redis 命中）之后的续期条数，应为 0
	midBase := logLines()
	r8, _ := at(t0, 8*time.Second, "T=8s  服务器B 本地命中", addrB, sid)
	// 分段：记录 T=8s（本地命中续期）之后的续期条数，应为 1
	midBase2 := logLines()
	r37, _ := at(t0, 37*time.Second, "T=37s 服务器B 再请求", addrB, sid)

	fmt.Println("  断言：")
	ok := true
	ok = assertEq(!r0, "T=0s 在 A 上 Reused=false（建会话），实际 reused=%v", r0) && ok
	ok = assertEq(r5, "T=5s 在 B 上 Redis 命中，Reused=true，实际 reused=%v", r5) && ok
	ok = assertEq(r8, "T=8s 在 B 上本地命中并续期，Reused=true，实际 reused=%v", r8) && ok
	ok = assertEq(r37, "T=37s 在 B 上会话仍有效（已续期至约 T=38s），Reused=true，实际 reused=%v", r37) && ok

	// 分段断言：T=5s Redis 命中阶段不应产生续期（区间 [logBase, midBase)）
	n1 := renewLogCountInRange(logBase, midBase)
	ok = assertEq(n1 == 0, "T=5s Redis 命中阶段续期日志应为 0 条（Redis 路径不续期），实际 %d 条", n1) && ok
	// T=8s 本地命中应续期 1 次（LastRenewAt=0，立即满足冷却），区间 [midBase, midBase2)
	n2 := renewLogCountInRange(midBase, midBase2)
	ok = assertEq(n2 == 1, "T=8s 本地命中应续期 1 次（LastRenewAt=0 立即过冷却），实际 %d 条", n2) && ok
	// T=37s 距上次续期 29s，应再续期 1 次，区间 [midBase2, 末尾)
	n3 := renewLogCount(midBase2)
	ok = assertEq(n3 == 1, "T=37s 应续期 1 次（距上次续期 29s > 4s），实际 %d 条", n3) && ok

	if ok {
		fmt.Println("  => 用例 3 通过：Redis 命中不续期，下一次本地命中续期，续期后过期时间被推后")
	} else {
		fmt.Println("  => 用例 3 未通过")
		log.Fatal("用例 3 失败")
	}
}

// ---------- 用例 5 ----------

// case5 并发续期只回写一次：T=5s 50 并发（过冷却），T=6s 再 50 并发（冷却内）
func case5ConcurrentRenewOnce() {
	sid := sidOf("c5-concurrent")
	t0 := header("5", "验证并发续期只回写一次（CAS 抢占）", sid)
	markLogBase()

	fmt.Println("  步骤：T=0s 建会话；T=5s 同一时刻 50 并发；T=6s 再 50 并发")

	at(t0, 0, "T=0s  首次请求", addrA, sid)

	// batch 在 t0+d 时刻发起 n 个并发请求，返回并发结果以及该批的时间窗 [winFrom, winTo]
	batch := func(d time.Duration, label string, n int) (reusedCnt, nodeSame int, winFrom, winTo time.Time) {
		target := t0.Add(d)
		if wait := time.Until(target); wait > 0 {
			time.Sleep(wait)
		}
		winFrom = time.Now().Add(-500 * time.Millisecond)
		var wg sync.WaitGroup
		var rCnt, errCnt int64
		var firstNode atomic.Value
		var nSame int64
		start := make(chan struct{})
		wg.Add(n)
		for i := 0; i < n; i++ {
			go func() {
				defer wg.Done()
				<-start
				reused, nodeId, err := call(addrA, sid)
				if err != nil {
					atomic.AddInt64(&errCnt, 1)
					return
				}
				if reused {
					atomic.AddInt64(&rCnt, 1)
				}
				if old := firstNode.Load(); old == nil {
					firstNode.Store(nodeId)
					atomic.AddInt64(&nSame, 1)
				} else if old == nodeId {
					atomic.AddInt64(&nSame, 1)
				}
			}()
		}
		close(start)
		wg.Wait()
		winTo = time.Now().Add(500 * time.Millisecond)
		elapsed := time.Since(t0).Round(100 * time.Millisecond)
		fmt.Printf("  [T=%-6v] %s 并发=%d reused=%d err=%d 节点一致=%d\n",
			elapsed, label, n, atomic.LoadInt64(&rCnt), atomic.LoadInt64(&errCnt), atomic.LoadInt64(&nSame))
		return int(atomic.LoadInt64(&rCnt)), int(atomic.LoadInt64(&nSame)), winFrom, winTo
	}

	c1Reused, c1Same, _, _ := batch(5*time.Second, "T=5s  第一批50并发", 50)
	c2Reused, c2Same, _, _ := batch(6*time.Second, "T=6s  第二批50并发", 50)

	fmt.Println("  断言：")
	ok := true
	ok = assertEq(c1Reused == 50, "第一批 50 个全部 Reused=true，实际 %d", c1Reused) && ok
	ok = assertEq(c1Same == 50, "第一批 50 个返回节点完全一致，实际 %d", c1Same) && ok
	ok = assertEq(c2Reused == 50, "第二批 50 个全部 Reused=true，实际 %d", c2Reused) && ok
	ok = assertEq(c2Same == 50, "第二批 50 个返回节点与第一批一致，实际 %d", c2Same) && ok

	// 核心断言：两批共 100 个并发请求，全程只应回写 1 次。
	// 说明：续期日志在 SetSession 同步写 Redis 之后才打印，落盘时刻比请求发起晚约 1s，
	// 无法用请求发起时刻精确归属到某一批，因此以全程计数为准。
	// 若无 CAS 保护，50 个并发会各写一次，计数应为 50；实测 1 条即证明 CAS 收敛生效。
	nAll := renewLogCount(logBase)
	ok = assertEq(nAll == 1, "两批共 100 个并发请求，续期回写应只有 1 次（CAS 只放行一个），实际 %d 条", nAll) && ok

	// 补充验证：第二批之后等待日志落盘，再单独发起第三批（距上次续期已过冷却），
	// 用于确认冷却期间确实没有额外写入，且过冷却后可再次续期。
	time.Sleep(2 * time.Second)
	base3 := logLines()
	at(t0, 12*time.Second, "T=12s 第三批单次请求", addrA, sid)
	time.Sleep(2 * time.Second)
	n3 := renewLogCount(base3)
	ok = assertEq(n3 == 1, "T=12s 距上次续期已过 4s 冷却，应再续期 1 次，实际 %d 条", n3) && ok

	if ok {
		fmt.Println("  => 用例 5 通过：并发下 CAS 抢占只回写一次，冷却窗口内不重复续期")
	} else {
		fmt.Println("  => 用例 5 未通过")
		log.Fatal("用例 5 失败")
	}
}
