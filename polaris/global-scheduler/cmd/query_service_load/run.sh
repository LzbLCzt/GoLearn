#!/bin/bash
set -o pipefail

LOG_FILE="$(dirname "$0")/query_service_load.log"
rm -f "${LOG_FILE}"
go run ./polaris/global-scheduler/cmd/query_service_load \
    -addr=9.134.117.127:8085 -namespace=Test -service=lzb_llm_half_minute_test -call-timeout=20s 2>&1 | tee "${LOG_FILE}"

echo ""
echo ">>> 完整日志已保存: ${LOG_FILE}"

#./query_service_load -addr=9.134.117.127:8085 -namespace=Test -service=lzb_llm_test -call-timeout=1s