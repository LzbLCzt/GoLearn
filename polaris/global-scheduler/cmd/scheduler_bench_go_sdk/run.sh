#!/bin/bash
set -o pipefail

#go run ./polaris/global-scheduler/cmd/scheduler_bench_go_sdk \
go run ./ \
  -addr=9.141.64.64:8081 \
  -namespace=Test \
  -service=lzb_llm_test \
  -target-qps=1200 \
  -session-number=1 \
  -duration=10s
