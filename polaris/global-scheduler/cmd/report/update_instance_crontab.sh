#!/bin/bash
while true; do
  # port: 9000-15000 之间随机；healthy: true/false 随机
  port=$((RANDOM % 6001 + 9000))
  if (( RANDOM % 2 == 0 )); then
    healthy=true
    weight=RANDOM % 100
  else
    weight=RANDOM % 100
    healthy=true
  fi

  curl --location --request PUT 'http://30.163.76.56:8080/naming/v1/instances/main' \
  --header 'Platform-Token: a63acf6a46fd44f1ad892f80a2332c13' \
  --header 'Platform-Id: polaris-sdk-test' \
  --header 'Content-Type: application/json' \
  --header 'Cookie: x-client-ssid=7f602415:01a0bec39478:0d669f; x_host_key_access=97220098170d203108424eb8f2eb97e750352040_s' \
  --data '[
      {
      "service_token": "36a3e1cad9974294a2401f85fce0b462",
      "service": "lzb_llm_test",
      "namespace": "Test",
      "host": "1.1.1.1",
      "port": '"${port}"',
      "weight": '"${weight}"',
      "protocol": "grpc",
      "healthy": '"${healthy}"'
      }
  ]'
    echo ${port}, ${healthy}
    sleep 1
done
