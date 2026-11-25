#!/bin/bash
set -o pipefail

# discover-proxy 服务器地址（可按需修改）
SERVER_ADDR="11.140.167.196:8081"
NAMESPACE="Test"
SERVICE="lzb_recovery_test"
# 服务端监听秒数，0 表示由服务端决定
TIMEOUT=60

LOG_FILE="$(dirname "$0")/watch_demo.log"
rm -f "${LOG_FILE}"
go run ./polaris/discover.proxy/watch/example \
    -addr="${SERVER_ADDR}" -namespace="${NAMESPACE}" -service="${SERVICE}" \
    -timeout="${TIMEOUT}" 2>&1 | tee "${LOG_FILE}"
echo ""
echo ">>> 完整日志已保存: ${LOG_FILE}"
