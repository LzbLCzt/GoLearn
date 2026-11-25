#!/bin/bash
set -o pipefail

LOG_FILE="$(dirname "$0")/init_request.log"
rm -f "${LOG_FILE}"

go run ./polaris/metric/cmd \
    -addr=9.134.117.127:8090 \
    -namespace=Test \
    -service=lzb_ratelimit_test \
    -labels="appid:aaa|method:m1" \
    -quota-mode=WHOLE \
    -total="duration=1,maxAmount=100" \
    -client-id="94AC4E7B-2BE9-4248-9E18-D43A0E615854" \
    -count=5 \
    2>&1 | tee "${LOG_FILE}"

echo ""
echo ">>> 完整日志已保存: ${LOG_FILE}"
