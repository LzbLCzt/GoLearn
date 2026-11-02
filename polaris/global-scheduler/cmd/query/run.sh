#!/bin/bash
set -o pipefail

LOG_FILE="$(dirname "$0")/query.log"
rm -f "${LOG_FILE}"

# `-a`：强制重新编译所有依赖包，**禁用增量缓存复用**，全部从头编译
go run -a ./polaris/global-scheduler/cmd/query \
    -addr=9.134.117.127:8085 \
    -namespace=Test \
    -service=lzb_llm_half_minute_test \
    -instance="host=1.1.1.1,port=8008" \
    -instance="host=1.1.1.2,port=8080" \
    2>&1 | tee "${LOG_FILE}"

echo ""
echo ">>> 完整日志已保存: ${LOG_FILE}"
