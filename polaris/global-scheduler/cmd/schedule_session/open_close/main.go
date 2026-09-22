// 验证「一、会话开启条件与降级」四个用例。
//
// 判定依据：
//   - 走会话保持：同一 sid 连续请求返回同一节点且 Reused=true；
//     服务端日志出现 [SessionAlgo] Schedule isP2C
//   - 降级到 P2C：请求之间节点会分散到多个实例，且 Reused 恒为 false；
//     服务端日志出现 p2c schedule get load 而非 SessionAlgo
//
// 用例 4 需要 sessionEnable=false，脚本无法自动改动态配置，
// 会打印手工操作步骤后跳过。
package main

import (
	"flag"
	"fmt"
	"log"
	"strings"
	"time"

	"GoLearn/polaris/global-scheduler/cmd/schedule_session/common"
)

const defaultTTL int64 = 30

var fixedSid string

func main() {
	var only string
	flag.StringVar(&only, "case", "", "只执行指定用例，如 1 / 1,2；为空则全部执行")
	flag.StringVar(&common.Namespace, "namespace", common.Namespace, "北极星命名空间")
	flag.StringVar(&common.Service, "service", common.Service, "北极星服务名")
	var sid string
	flag.StringVar(&sid, "sid", "", "固定 sessionId（用例 4b 使用）")
	flag.Parse()
	fixedSid = sid

	cli, err := common.NewClient(common.AddrA, common.AddrB)
	if err != nil {
		log.Fatal(err)
	}
	defer cli.Close()

	cases := map[string]func(*common.Client){
		"1":  case1ValidSessionID,
		"2":  case2EmptySessionID,
		"3":  case3TooLongSessionID,
		"4":  case4SessionDisabled,
		"4b": case4bVerifyDisabled,
	}

	want := []string{"1", "2", "3", "4"}
	if only != "" {
		want = strings.Split(only, ",")
	}

	fmt.Println("########## 一、会话开启条件与降级 ##########")
	failed := []string{}
	for _, c := range want {
		fn, ok := cases[strings.TrimSpace(c)]
		if !ok {
			fmt.Printf("\n[skip] 用例 %s 无脚本实现\n", c)
			continue
		}
		fn(cli)
	}

	fmt.Println("\n########## 汇总 ##########")
	if len(failed) == 0 {
		fmt.Println("本块全部用例通过")
		return
	}
	fmt.Printf("以下用例未通过：%s\n", strings.Join(failed, ", "))
}

// 用例 1：sessionEnable=true 且 sid 合法 → 走会话保持，连续 5 次返回同一节点，后 4 次 Reused=true
func case1ValidSessionID(cli *common.Client) {
	sid := common.SidOf("s1-valid")
	t0 := common.Header("1", "sessionEnable=true + 合法 session_id → 走会话保持", sid)

	fmt.Println("  步骤：同一 sid 连续请求 5 次，每次间隔 1s，全部打在服务器 A")

	rs := make([]common.Result, 5)
	for i := 0; i < 5; i++ {
		rs[i] = cli.CallAt(t0, time.Duration(i)*time.Second,
			fmt.Sprintf("T=%ds 第%d次请求", i, i+1), common.AddrA, sid, defaultTTL)
	}

	fmt.Println("  预期：1. 走会话保持；2. 五次返回节点不变；3. 后 4 次 Reused=true")
	fmt.Println("  断言：")
	ok := true
	ok = common.Assert(!rs[0].Reused && rs[0].Ok(),
		"第 1 次为首次下发，Reused=false，实际 reused=%v", rs[0].Reused) && ok

	same, node := common.AllSameNode(rs)
	ok = common.Assert(same, "五次请求返回节点完全一致，实际 same=%v node=%s", same, common.Short(node)) && ok

	rest := rs[1:]
	ok = common.Assert(common.AllReused(rest),
		"后 4 次全部 Reused=true，实际 reused 计数=%d/%d",
		common.CountReused(rest), len(rest)) && ok

	if ok {
		fmt.Println("  => 用例 1 通过：走会话保持，节点稳定复用")
	} else {
		fmt.Println("  => 用例 1 未通过")
		log.Fatal("用例 1 失败，停止后续用例")
	}
}

// 用例 2：sid 为空 → 不走会话保持，降级普通 P2C
func case2EmptySessionID(cli *common.Client) {
	t0 := common.Header("2", "sessionEnable=true + session_id 为空 → 降级普通 P2C", "(空)")

	fmt.Println("  步骤：sid 为空，连续请求 20 次（间隔 200ms），全部打在服务器 A")
	fmt.Println("  说明：降级后每次都重新 P2C 选节点，单次样本不足以判断，故用 20 次看节点分布")

	rs := make([]common.Result, 20)
	for i := 0; i < 20; i++ {
		rs[i] = cli.CallAt(t0, time.Duration(i)*200*time.Millisecond,
			fmt.Sprintf("第%d次请求(空sid)", i+1), common.AddrA, "", defaultTTL)
	}

	dist := common.DistinctNodes(rs)
	fmt.Println("  预期：1. 不走会话保持；2. 按 P2C 分散到多个节点，Reused 恒为 false")
	fmt.Println("  断言：")
	ok := true
	ok = common.Assert(common.NoReused(rs),
		"20 次请求 Reused 全部为 false，实际 reused 计数=%d/%d",
		common.CountReused(rs), len(rs)) && ok
	ok = common.Assert(len(dist) >= 2,
		"节点分散到至少 2 个实例（证明未做会话保持），实际分布=%v", dist) && ok

	if ok {
		fmt.Println("  => 用例 2 通过：空 sid 降级 P2C，节点分散且无复用标记")
	} else {
		fmt.Println("  => 用例 2 未通过")
		log.Fatal("用例 2 失败，停止后续用例")
	}
}

// 用例 3：sid 超长 → 不走会话保持，降级普通 P2C
//
// 代码事实：IsValidSessionID 判定为 sid != "" && len(sid) <= 256，
// 因此 256 长度仍然合法、会走会话保持；只有 > 256（即 >= 257）才非法。
func case3TooLongSessionID(cli *common.Client) {
	t0 := common.Header("3", "sessionEnable=true + 超长 session_id → 降级普通 P2C", "(长度257)")

	longSid := strings.Repeat("x", 257) // > maxSessionIDLen(256)
	fmt.Printf("  步骤：sid 长度 %d（超过上限 256），连续请求 20 次（间隔 200ms），全部打在服务器 A\n", len(longSid))

	rs := make([]common.Result, 20)
	for i := 0; i < 20; i++ {
		rs[i] = cli.CallAt(t0, time.Duration(i)*200*time.Millisecond,
			fmt.Sprintf("第%d次请求(长sid)", i+1), common.AddrA, longSid, defaultTTL)
	}

	dist := common.DistinctNodes(rs)
	fmt.Println("  预期：1. 不走会话保持；2. 按 P2C 分散到多个节点，Reused 恒为 false")
	fmt.Println("  断言：")
	ok := true
	ok = common.Assert(common.NoReused(rs),
		"20 次请求 Reused 全部为 false，实际 reused 计数=%d/%d",
		common.CountReused(rs), len(rs)) && ok
	ok = common.Assert(len(dist) >= 2,
		"节点分散到至少 2 个实例（证明未做会话保持），实际分布=%v", dist) && ok

	fmt.Println("  补充：同时验证边界长度 256 仍然合法（走会话保持）")
	edgeSid := strings.Repeat("y", 256)
	rsEdge := make([]common.Result, 5)
	for i := 0; i < 5; i++ {
		rsEdge[i] = cli.CallAt(t0, 25*time.Second+time.Duration(i)*time.Second,
			fmt.Sprintf("第%d次请求(sid=256)", i+1), common.AddrA, edgeSid, defaultTTL)
	}
	edgeSame, _ := common.AllSameNode(rsEdge)
	edgeReused := common.CountReused(rsEdge[1:])
	ok = common.Assert(edgeSame && edgeReused == 4,
		"sid 长度 256 仍走会话保持（节点一致且后 4 次 Reused=true），实际 same=%v reused=%d/4",
		edgeSame, edgeReused) && ok

	if ok {
		fmt.Println("  => 用例 3 通过：sid 长度 257 降级 P2C；边界 256 仍走会话保持")
		fmt.Println("     注：文档写「长度 >= 256 非法」与代码不符，代码判定是 > 256 才非法")
	} else {
		fmt.Println("  => 用例 3 未通过")
		log.Fatal("用例 3 失败，停止后续用例")
	}
}

// 用例 4：sessionEnable=false + 合法 sid → 不走会话保持，降级普通 P2C
//
// sessionEnable 来自动态配置（dynamic-weight 的 schedule_config），脚本无法自动修改，
// 这里打印手工步骤，待配置关闭后再由 -case=4 单独跑（或用 -case=4b 直接验证当前开启态）。
func case4SessionDisabled(cli *common.Client) {
	sid := common.SidOf("s4-disabled")
	common.Header("4", "sessionEnable=false + 合法 session_id → 降级普通 P2C", sid)

	fmt.Println("  本用例依赖动态配置 session_enable=false，脚本无法自动修改，需手工配合：")
	fmt.Println("    1) 通过 dynamic-weight 接口把 Test/lzb_llm_test 的 schedule_config")
	fmt.Println("       改为 {\"session\":{\"session_enable\":false}}，等待配置推送生效（约 10s）")
	fmt.Println("    2) 保持 session_enable=false，执行：")
	fmt.Printf("       go run ./polaris/global-scheduler/cmd/schedule_session/open_close -case=4b -sid=%s\n", sid)
	fmt.Println("    3) 验证结束后把 session_enable 改回 true")
	fmt.Println()
	fmt.Println("  预期：1. 不走会话保持；2. 节点分散到多个实例，Reused 恒为 false")
	fmt.Println("  判定：与用例 2/3 相同——20 次请求 Reused 全 false 且节点分散 >= 2 个")
	fmt.Println()
	fmt.Println("  当前环境 session_enable=true，以下先按「开启态」跑一遍作为对照（应全部命中会话）")

	t0 := time.Now()
	rs := make([]common.Result, 5)
	for i := 0; i < 5; i++ {
		rs[i] = cli.CallAt(t0, time.Duration(i)*time.Second,
			fmt.Sprintf("T=%ds 第%d次请求", i, i+1), common.AddrA, sid, defaultTTL)
	}
	same, _ := common.AllSameNode(rs)
	reused := common.CountReused(rs[1:])
	fmt.Println("  对照结果（session_enable=true 时的基线）：")
	common.Assert(same && reused == 4,
		"开启态下节点一致且后 4 次 Reused=true（关闭后应变为分散且全 false），实际 same=%v reused=%d/4",
		same, reused)
	fmt.Println("  => 用例 4 已跳过（需手工改配置），上面仅为开启态对照")
}

// case4bVerifyDisabled 在手工把 session_enable 改为 false 之后执行，做真正的降级验证。
func case4bVerifyDisabled(cli *common.Client) {
	sid := fixedSid
	if sid == "" {
		sid = common.SidOf("s4b-disabled")
	}
	t0 := common.Header("4b", "sessionEnable=false 已生效 → 验证降级普通 P2C", sid)

	fmt.Println("  前提：已通过 dynamic-weight 把 schedule_config 改为 session_enable=false 且配置已生效")
	fmt.Println("  步骤：合法 sid 连续请求 20 次（间隔 200ms），全部打在服务器 A")

	rs := make([]common.Result, 20)
	for i := 0; i < 20; i++ {
		rs[i] = cli.CallAt(t0, time.Duration(i)*200*time.Millisecond,
			fmt.Sprintf("第%d次请求", i+1), common.AddrA, sid, defaultTTL)
	}

	dist := common.DistinctNodes(rs)
	fmt.Println("  预期：1. 不走会话保持；2. 按 P2C 分散到多个节点，Reused 恒为 false")
	fmt.Println("  断言：")
	ok := true
	ok = common.Assert(common.NoReused(rs),
		"20 次请求 Reused 全部为 false，实际 reused 计数=%d/%d",
		common.CountReused(rs), len(rs)) && ok
	ok = common.Assert(len(dist) >= 2,
		"节点分散到至少 2 个实例（证明未做会话保持），实际分布=%v", dist) && ok

	if ok {
		fmt.Println("  => 用例 4 通过：sessionEnable=false 时降级 P2C，节点分散且无复用标记")
		fmt.Println("     提醒：验证后记得把 session_enable 改回 true")
	} else {
		fmt.Println("  => 用例 4 未通过：请确认 session_enable=false 配置是否已推送生效")
		log.Fatal("用例 4 失败")
	}
}
