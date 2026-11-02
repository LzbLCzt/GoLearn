#!/bin/bash
set -o pipefail

LOG_FILE="$(dirname "$0")/query_all.log"
rm -f "${LOG_FILE}"

# 不传 -instance，查询服务下全部实例（走服务发现）
go run -a ./polaris/global-scheduler/cmd/query \
    -addr=9.134.117.127:8085 \
    -namespace=Test \
    -service=lzb_llm_half_minute_test \
    2>&1 | tee "${LOG_FILE}"

echo ""
echo ">>> 完整日志已保存: ${LOG_FILE}"
