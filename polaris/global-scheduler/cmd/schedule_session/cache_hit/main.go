// 验证「二、缓存命中与复用」六个用例。
//
// 关键前提（与代码一致，执行前需知悉）：
//  1. 会话 TTL=30s，本地缓存命中后有 4s 滑动续期冷却（sessionRenewCooldown），
//     即距上次续期 >= 4s 的本地命中会顺带续期并把过期时间推后 30s。
//  2. 因此「超过 TTL 后失效」这类用例，必须保证 TTL 期间不再发起任何请求，
//     否则会被滑动续期不断推迟，永远等不到过期。
//  3. 服务器 A/B 共享同一个 sessionRedis，但本地缓存各自独立。
package main

import (
	"flag"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"GoLearn/polaris/global-scheduler/cmd/schedule_session/common"
)

const defaultTTL int64 = 30

func main() {
	var only string
	flag.StringVar(&only, "case", "", "只执行指定用例，如 1 / 1,2,6；为空则全部执行")
	flag.StringVar(&common.Namespace, "namespace", common.Namespace, "北极星命名空间")
	flag.StringVar(&common.Service, "service", common.Service, "北极星服务名")
	flag.Parse()

	cli, err := common.NewClient(common.AddrA, common.AddrB)
	if err != nil {
		log.Fatal(err)
	}
	defer cli.Close()

	cases := map[string]func(*common.Client){
		"1": case1SameServerHit,
		"2": case2CrossServerSameNode,
		"3": case3DifferentSidDifferentNode,
		"4": case4FirstVsSecond,
		"5": case5ConcurrentSameSid,
		"6": case6AfterTTL,
	}

	want := []string{"1", "2", "3", "4", "5", "6"}
	if only != "" {
		want = strings.Split(only, ",")
	}

	fmt.Println("########## 二、缓存命中与复用 ##########")
	fmt.Println("前提：TTL=30s；本地命中后存在 4s 滑动续期冷却，持续请求会使会话不断续期")
	for _, c := range want {
		fn, ok := cases[strings.TrimSpace(c)]
		if !ok {
			fmt.Printf("\n[skip] 用例 %s 无脚本实现\n", c)
			continue
		}
		fn(cli)
	}

	fmt.Println("\n########## 汇总：本块用例执行完毕 ##########")
}

// 用例 1：同一 sid 连续请求打在同一台服务器 → 本地缓存命中，返回同一节点，Reused=true
func case1SameServerHit(cli *common.Client) {
	sid := common.SidOf("h1-samesrv")
	t0 := common.Header("1", "同一 sid 连续请求打在同一台服务器 → 本地缓存命中", sid)

	fmt.Println("  步骤：同一 sid 连续请求 5 次，间隔 1s，全部打在服务器 A（均在 TTL 内）")

	rs := make([]common.Result, 5)
	for i := 0; i < 5; i++ {
		rs[i] = cli.CallAt(t0, time.Duration(i)*time.Second,
			fmt.Sprintf("T=%ds 第%d次请求", i, i+1), common.AddrA, sid, defaultTTL)
	}

	fmt.Println("  预期：本地缓存命中，返回同一节点，Reused=true")
	fmt.Println("  断言：")
	ok := true
	same, node := common.AllSameNode(rs)
	ok = common.Assert(same, "5 次请求返回节点完全一致，实际 same=%v node=%s", same, common.Short(node)) && ok
	ok = common.Assert(common.CountReused(rs[1:]) == 4,
		"后 4 次 Reused=true（本地缓存命中），实际=%d/4", common.CountReused(rs[1:])) && ok

	if ok {
		fmt.Println("  => 用例 1 通过：本地缓存持续命中")
	} else {
		fmt.Println("  => 用例 1 未通过")
		log.Fatal("用例 1 失败，停止后续用例")
	}
}

// 用例 2：同一 sid 先打 A 再打 B → A、B 返回节点完全一致，Reused=true
func case2CrossServerSameNode(cli *common.Client) {
	sid := common.SidOf("h2-cross")
	t0 := common.Header("2", "同一 sid 先打服务器A 再打服务器B → 跨机返回同一节点", sid)

	fmt.Println("  步骤：T=0s 打 A 建会话；T=2s/4s 继续打 A；T=6s 打 B（B 本地无缓存，走 Redis 命中）")
	fmt.Println("  说明：A/B 共享 sessionRedis，B 首次应通过 Redis 拿到同一会话")

	rA1 := cli.CallAt(t0, 0, "T=0s A 首次(建会话)", common.AddrA, sid, defaultTTL)
	rA2 := cli.CallAt(t0, 2*time.Second, "T=2s A 第二次", common.AddrA, sid, defaultTTL)
	rA3 := cli.CallAt(t0, 4*time.Second, "T=4s A 第三次", common.AddrA, sid, defaultTTL)
	rB1 := cli.CallAt(t0, 6*time.Second, "T=6s B 首次(Redis命中)", common.AddrB, sid, defaultTTL)
	rB2 := cli.CallAt(t0, 8*time.Second, "T=8s B 第二次", common.AddrB, sid, defaultTTL)

	fmt.Println("  预期：服务器 A、B 返回节点完全一致，Reused=true")
	fmt.Println("  断言：")
	ok := true
	all := []common.Result{rA1, rA2, rA3, rB1, rB2}
	same, node := common.AllSameNode(all)
	ok = common.Assert(same, "A 与 B 返回节点完全一致，实际 same=%v node=%s", same, common.Short(node)) && ok
	ok = common.Assert(rB1.Ok() && rB1.Reused,
		"B 首次请求 Reused=true（Redis 命中会话），实际 reused=%v", rB1.Reused) && ok
	ok = common.Assert(rB2.Ok() && rB2.Reused,
		"B 第二次请求 Reused=true，实际 reused=%v", rB2.Reused) && ok
	ok = common.Assert(rA1.NodeId == rB1.NodeId && rB1.NodeId == rB2.NodeId,
		"A、B 三次请求节点 id 相同，实际 A=%s B1=%s B2=%s",
		common.Short(rA1.NodeId), common.Short(rB1.NodeId), common.Short(rB2.NodeId)) && ok

	if ok {
		fmt.Println("  => 用例 2 通过：跨服务器通过 Redis 共享会话，节点一致")
	} else {
		fmt.Println("  => 用例 2 未通过")
		log.Fatal("用例 2 失败，停止后续用例")
	}
}

// 用例 3：不同 sid 并发请求 → 不同 sid 可落到不同节点
func case3DifferentSidDifferentNode(cli *common.Client) {
	t0 := common.Header("3", "不同 sid 并发请求 → 可落到不同节点", "(多个不同sid)")

	const n = 12
	fmt.Printf("  步骤：%d 个不同 sid 同一时刻并发请求，全部打在服务器 A\n", n)

	sids := make([]string, n)
	for i := 0; i < n; i++ {
		sids[i] = fmt.Sprintf("h3-diff-%d-%d", time.Now().UnixMilli(), i)
	}

	results := make([]common.Result, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx] = cli.Call(common.AddrA, sids[idx], defaultTTL)
		}(i)
	}
	close(start)
	wg.Wait()

	dist := common.DistinctNodes(results)
	fmt.Printf("  [T=%-6v] 并发 %d 个不同 sid，节点分布=%v\n", common.Elapsed(t0), n, dist)

	fmt.Println("  预期：不同 sid 可落到不同节点")
	fmt.Println("  断言：")
	ok := true
	ok = common.Assert(len(dist) >= 2,
		"%d 个不同 sid 至少落到 2 个不同节点，实际分布=%v", n, dist) && ok
	ok = common.Assert(common.CountErr(results) == 0,
		"全部请求无错误，实际 err=%d", common.CountErr(results)) && ok

	if ok {
		fmt.Println("  => 用例 3 通过：不同 sid 各自建会话，可分散到不同节点")
	} else {
		fmt.Println("  => 用例 3 未通过")
		log.Fatal("用例 3 失败，停止后续用例")
	}
}

// 用例 4：同一 sid 首次请求 vs 第二次请求 → 首次 Reused=false，第二次 Reused=true
func case4FirstVsSecond(cli *common.Client) {
	sid := common.SidOf("h4-first")
	t0 := common.Header("4", "同一 sid 首次 vs 第二次请求 → Reused 由 false 变 true", sid)

	fmt.Println("  步骤：T=0s 首次请求；T=2s 第二次请求（均打服务器 A，间隔在 TTL 内）")

	r1 := cli.CallAt(t0, 0, "T=0s 首次请求", common.AddrA, sid, defaultTTL)
	r2 := cli.CallAt(t0, 2*time.Second, "T=2s 第二次请求", common.AddrA, sid, defaultTTL)

	fmt.Println("  预期：首次响应 Reused=false；第二次响应 Reused=true")
	fmt.Println("  断言：")
	ok := true
	ok = common.Assert(r1.Ok() && !r1.Reused,
		"首次请求 Reused=false（新建会话），实际 reused=%v", r1.Reused) && ok
	ok = common.Assert(r2.Ok() && r2.Reused,
		"第二次请求 Reused=true（命中缓存），实际 reused=%v", r2.Reused) && ok
	ok = common.Assert(r1.NodeId == r2.NodeId,
		"两次请求返回同一节点，实际 %s vs %s", common.Short(r1.NodeId), common.Short(r2.NodeId)) && ok

	if ok {
		fmt.Println("  => 用例 4 通过：首次新建、第二次复用")
	} else {
		fmt.Println("  => 用例 4 未通过")
		log.Fatal("用例 4 失败，停止后续用例")
	}
}

// 用例 5：50 个并发请求携带同一 sid → 响应返回节点完全一致
func case5ConcurrentSameSid(cli *common.Client) {
	sid := common.SidOf("h5-concurrent")
	t0 := common.Header("5", "50 个并发请求携带同一 sid → 返回节点完全一致", sid)

	fmt.Println("  步骤：T=0s 先建会话；T=3s 同一时刻发起 50 个并发请求（打服务器 A）")

	r0 := cli.CallAt(t0, 0, "T=0s 首次建会话", common.AddrA, sid, defaultTTL)
	rs := cli.BatchAt(t0, 3*time.Second, "T=3s 50并发(同一sid)", common.AddrA, sid, defaultTTL, 50)

	fmt.Println("  预期：50 个响应返回节点完全一致（首次可能因并发重算出现少量 false，故以节点一致为准）")
	fmt.Println("  断言：")
	ok := true
	same, node := common.AllSameNode(rs)
	ok = common.Assert(same, "50 个并发响应节点完全一致，实际 same=%v node=%s", same, common.Short(node)) && ok
	ok = common.Assert(common.CountErr(rs) == 0, "50 个并发全部无错误，实际 err=%d", common.CountErr(rs)) && ok
	ok = common.Assert(r0.NodeId == node,
		"并发返回的节点与首次建会话的节点一致，实际 %s vs %s",
		common.Short(r0.NodeId), common.Short(node)) && ok

	if ok {
		fmt.Println("  => 用例 5 通过：同一 sid 并发由 singleflight 收敛，节点一致")
	} else {
		fmt.Println("  => 用例 5 未通过")
		log.Fatal("用例 5 失败，停止后续用例")
	}
}

// 用例 6：同一 sid 请求超过 TTL 后再次请求 → 节点可能变化，且 Reused=false
//
// 关键：必须在 TTL(30s) 期间完全静默，不能有滑动续期把它推迟。
func case6AfterTTL(cli *common.Client) {
	sid := common.SidOf("h6-afterttl")
	t0 := common.Header("6", "同一 sid 超过 TTL 后再次请求 → 缓存失效重算", sid)

	fmt.Println("  步骤：")
	fmt.Println("    T=0s  首次请求建立会话（TTL=30s）")
	fmt.Println("    T=1s  第二次请求确认命中（Reused=true）")
	fmt.Println("    T=1s ~ T=35s 期间完全静默，不再发起任何请求（避免滑动续期推迟过期）")
	fmt.Println("    T=35s 第三次请求（已超过 TTL=30s）")

	r1 := cli.CallAt(t0, 0, "T=0s  首次请求", common.AddrA, sid, defaultTTL)
	r2 := cli.CallAt(t0, 1*time.Second, "T=1s  第二次请求", common.AddrA, sid, defaultTTL)
	fmt.Println("    （T=1s ~ T=35s 静默等待，不发起请求）")
	r3 := cli.CallAt(t0, 35*time.Second, "T=35s 第三次请求(过TTL)", common.AddrA, sid, defaultTTL)

	fmt.Println("  预期：超过 TTL 后响应节点可能出现变化，且 Reused=false")
	fmt.Println("  断言：")
	ok := true
	ok = common.Assert(r1.Ok() && !r1.Reused, "首次 Reused=false，实际 reused=%v", r1.Reused) && ok
	ok = common.Assert(r2.Ok() && r2.Reused, "T=1s 命中缓存 Reused=true，实际 reused=%v", r2.Reused) && ok
	ok = common.Assert(r3.Ok() && !r3.Reused,
		"T=35s（已过 TTL）缓存失效重算，Reused=false，实际 reused=%v", r3.Reused) && ok
	fmt.Printf("     节点变化参考：首次=%s(%s)，过TTL后=%s(%s)\n",
		common.Short(r1.NodeId), r1.Host, common.Short(r3.NodeId), r3.Host)

	if ok {
		fmt.Println("  => 用例 6 通过：静默超过 TTL 后缓存自然失效并重算")
	} else {
		fmt.Println("  => 用例 6 未通过")
		log.Fatal("用例 6 失败，停止后续用例")
	}
}
