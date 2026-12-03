#!/bin/bash
set -o pipefail

LOG_FILE="$(dirname "$0")/acquire.log"
rm -f "${LOG_FILE}"

go run ./polaris/metric/cmd/acquire \
    -addr=9.134.117.127:8090 \
    -namespace=Test \
    -service=lzb_ratelimit_test \
    -labels="appid:aaa|method:m1" \
    -total="duration=1,maxAmount=1" \
    -total="duration=10,maxAmount=10" \
    -count=10 \
    2>&1 | tee "${LOG_FILE}"

echo ""
echo ">>> 完整日志已保存: ${LOG_FILE}"
