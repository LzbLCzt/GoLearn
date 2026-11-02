#!/bin/bash
set -o pipefail

# ==================== Schedule 接口性能压测 ====================
# 可调参数集中在这里，改完直接执行 ./run.sh 即可。
# 完整参数说明见 main.go 的 flag 定义，或执行 go run ... -h

# ---------- 服务端信息 ----------
ADDR="9.134.117.127:8085"        # global-scheduler gRPC 地址，多个用逗号分隔
#ADDR="11.181.40.198:8080"        # global-scheduler gRPC 地址，多个用逗号分隔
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
QPS=50000                         # 目标 QPS；0=不限速（并发模式，以 CONCURRENCY 控制并发）
CONCURRENCY=2000                   # 并发 worker 数
DURATION=120s                     # 压测持续时间
WARMUP=3s                        # 预热时长（不计入统计）
CALL_TIMEOUT=3s                  # 单次调用超时
CONNS=1                          # 每个地址的 gRPC 连接数（提高吞吐可加大）
REPLICA=0                        # 副本数，0=不设置（服务端默认返回 1 个节点）

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# 自动定位 GoLearn 项目根目录（向上查找含 go.mod 且模块路径匹配的目录），
# 使 run.sh 在任意 cwd 下都能执行，不依赖「必须在项目根目录运行」。
PROJECT_ROOT="${SCRIPT_DIR}"
while [ "${PROJECT_ROOT}" != "/" ]; do
    if [ -f "${PROJECT_ROOT}/go.mod" ]; then
        break
    fi
    PROJECT_ROOT="$(dirname "${PROJECT_ROOT}")"
done
if [ ! -f "${PROJECT_ROOT}/go.mod" ]; then
    echo "错误：未能定位项目根目录（未找到 go.mod），请检查脚本位置" >&2
    exit 1
fi

# 压测包路径：相对项目根目录，供 go run 使用
PKG_DIR="${SCRIPT_DIR#"${PROJECT_ROOT}"/}"


# ---------- 执行 ----------
LOG_FILE="${SCRIPT_DIR}/bench.log"
rm -f "${LOG_FILE}"

echo "项目根目录    : ${PROJECT_ROOT}"
echo "压测包        : ./${PKG_DIR}"
echo "目标 QPS      : ${QPS}"
echo "持续时间      : ${DURATION}"
echo "日志          : ${LOG_FILE}"
echo ""

# 注意：不要用 `| tee` 之后再接 head/tail 截断输出。
# head 读够行数会关闭管道，程序继续写时收到 SIGPIPE 被直接杀死，
# 导致压测提前结束（实测 -duration=60s 配 `| head -8` 仅跑了 2 秒）。
# 这里先 cd 到项目根目录（使包路径始终有效），再重定向到日志文件。
cd "${PROJECT_ROOT}" || exit 1

go run "./${PKG_DIR}" \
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
