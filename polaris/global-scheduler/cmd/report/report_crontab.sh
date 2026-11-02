#!/bin/bash
set -o pipefail

LOG_FILE="$(dirname "$0")/report.log"
rm -f "${LOG_FILE}"

while true; do
  INSTANCE_ARGS=()
  for i in $(seq 1 2); do
      kv_cache_usage_perc=$(awk -v r=$RANDOM 'BEGIN{printf "%.2f", r/32767}')
      port=$((RANDOM % 5000 + 9000))
      num_requests_running=$((RANDOM % 500))
      num_requests_waiting=$((RANDOM % 201))
      INSTANCE_ARGS+=(-instance="host=1.1.1.1,port=${port},kv_cache_usage_perc=${kv_cache_usage_perc},num_requests_running=${num_requests_running},num_requests_waiting=${num_requests_waiting}")
  done

  echo "INSTANCE_ARGS: ${INSTANCE_ARGS[@]}"

  # `-a`：强制重新编译所有依赖包，**禁用增量缓存复用**，全部从头编译
  #go run -a ./polaris/global-scheduler/cmd/Report \
  ./polaris/global-scheduler/cmd/report/report \
      -namespace=Test \
      -service=lzb_llm_test \
      -call-timeout=180s \
      "${INSTANCE_ARGS[@]}" \
      2>&1 | tee "${LOG_FILE}"
  sleep 1
done
echo ""
echo ">>> 完整日志已保存: ${LOG_FILE}"
