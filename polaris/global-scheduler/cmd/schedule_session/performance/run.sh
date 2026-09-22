#!/bin/bash
set -o pipefail

# ==================== Schedule 接口性能压测 ====================
# 可调参数集中在这里，改完直接执行 ./run.sh 即可。
# 完整参数说明见 main.go 的 flag 定义，或执行 go run ... -h

# ---------- 服务端信息 ----------
ADDR="9.134.117.127:8085"        # global-scheduler gRPC 地址，多个用逗号分隔
NAMESPACE="Test"                 # 北极星命名空间
SERVICE="lzb_llm_test"           # 北极星服务名
LB="p2c"                         # 负载均衡策略: wrr | p2c

# ---------- 会话信息 ----------
SESSION_ID="123456"                    # 固定 session_id；留空则按下面的策略生成
SESSION_PREFIX="bench"           # session_id 前缀
SESSION_POOL=0                   # 会话池大小：0=每请求新会话，>0=从池中取
SESSION_MODE="roundrobin"        # 会话池取用策略: roundrobin | random
SESSION_TTL=30                   # 会话 TTL（秒）

# ---------- 压测参数 ----------
QPS=10000                         # 目标 QPS；0=不限速（并发模式，以 CONCURRENCY 控制并发）
CONCURRENCY=256                   # 并发 worker 数
DURATION=60s                     # 压测持续时间
WARMUP=3s                        # 预热时长（不计入统计）
CALL_TIMEOUT=3s                  # 单次调用超时
CONNS=1                          # 每个地址的 gRPC 连接数（提高吞吐可加大）
REPLICA=0                        # 副本数，0=不设置（服务端默认返回 1 个节点）

# ---------- 执行 ----------
LOG_FILE="$(dirname "$0")/bench.log"
rm -f "${LOG_FILE}"

go run ./polaris/global-scheduler/cmd/schedule_session/performance \
    -addr="${ADDR}" \
    -namespace="${NAMESPACE}" \
    -service="${SERVICE}" \
    -lb="${LB}" \
    -session-id="${SESSION_ID}" \
    -session-prefix="${SESSION_PREFIX}" \
    -session-pool="${SESSION_POOL}" \
    -session-mode="${SESSION_MODE}" \
    -session-ttl="${SESSION_TTL}" \
    -qps="${QPS}" \
    -concurrency="${CONCURRENCY}" \
    -duration="${DURATION}" \
    -warmup="${WARMUP}" \
    -call-timeout="${CALL_TIMEOUT}" \
    -conns="${CONNS}" \
    -replica="${REPLICA}" 2>&1 | tee "${LOG_FILE}"

echo ""
echo ">>> 完整日志已保存: ${LOG_FILE}"
