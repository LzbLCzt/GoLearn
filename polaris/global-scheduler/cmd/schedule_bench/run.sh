#!/bin/bash
set -o pipefail

LOG_FILE="$(dirname "$0")/bench_dual.log"
rm "${LOG_FILE}"
go run ./polaris/global-scheduler/cmd/schedule_bench \
-namespace=Test -service=lzb_llm_test -concurrency=400 -session-number=2 -duration=120s -addr=9.134.117.127:8085

echo ""
echo ">>> 完整日志已保存: ${LOG_FILE}"
