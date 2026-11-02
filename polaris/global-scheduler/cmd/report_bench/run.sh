#!/bin/bash
set -o pipefail

# 用法: ./run.sh [concurrency] [duration]
#   concurrency: 并发度，默认 50
#   duration   : 压测时长（Go duration 格式），默认 30s
# 示例:
#   ./run.sh                # concurrency=50, duration=30s
#   ./run.sh 100            # concurrency=100, duration=30s
#   ./run.sh 100 60s        # concurrency=100, duration=60s

CONCURRENCY="${1:-50}"
DURATION="${2:-30s}"

LOG_FILE="$(dirname "$0")/report_bench.log"
rm -f "${LOG_FILE}"

go run ./polaris/global-scheduler/cmd/report_bench \
    -addr=9.134.117.127:8085 \
    -namespace=Test \
    -service=lzb_llm_test \
    -concurrency="${CONCURRENCY}" \
    -duration="${DURATION}" 2>&1 | tee "${LOG_FILE}"

echo ""
echo ">>> 完整日志已保存: ${LOG_FILE}"
