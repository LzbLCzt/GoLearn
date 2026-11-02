#!/bin/bash
set -o pipefail

LOG_FILE="$(dirname "$0")/bench_dual.log"
rm "${LOG_FILE}"
go run ./polaris/global-scheduler/cmd/report \
          -addr=9.134.117.127:8085 \
          -namespace=Test \
          -service=lzb_llm_half_minute_test \
          -instance="host=1.1.1.1,port=9000,kv_cache_usage_perc=0.32,num_requests_running=10001,num_requests_waiting=20" \
          -instance="host=1.1.1.1,port=9001,kv_cache_usage_perc=0.32,num_requests_running=10002,num_requests_waiting=20" \
\          2>&1 | tee "${LOG_FILE}"

echo ""
echo ">>> 完整日志已保存: ${LOG_FILE}"
