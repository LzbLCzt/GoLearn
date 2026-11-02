#!/bin/bash
set -o pipefail

LOG_FILE="$(dirname "$0")/report.log"
rm -f "${LOG_FILE}"

# `-a`：强制重新编译所有依赖包，**禁用增量缓存复用**，全部从头编译
while true; do
  ./report \
      -addr=9.134.117.127:8085 \
      -namespace=Test \
      -service=lzb_llm_test \
      -instance="host=1.1.1.1,port=10000,kv_cache_usage_perc=0.32,num_requests_running=70,num_requests_waiting=20" \
      -instance="host=1.1.1.1,port=10001,kv_cache_usage_perc=0.12,num_requests_running=30,num_requests_waiting=20" \
      2>&1 | tee "${LOG_FILE}"

  sleep 1

  ./report \
      -addr=9.134.117.127:8085 \
      -namespace=Test \
      -service=lzb_llm_test \
      -instance="host=1.1.1.1,port=10000,kv_cache_usage_perc=0.62,num_requests_running=20,num_requests_waiting=50" \
      -instance="host=1.1.1.1,port=10001,kv_cache_usage_perc=0.32,num_requests_running=10,num_requests_waiting=0" \
      2>&1 | tee "${LOG_FILE}"
  echo ""
  echo ">>> 完整日志已保存: ${LOG_FILE}"

  sleep 1
done