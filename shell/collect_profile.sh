
#!/bin/bash
HOST=${1:-localhost:6060}
OUT=profile_$(date +%Y%m%d_%H%M%S)
mkdir -p $OUT

echo "采样 30s CPU profile..."
curl -s "http://${HOST}/debug/pprof/profile?seconds=30" > $OUT/cpu.pb.gz &

echo "采 mutex profile..."
curl -s "http://${HOST}/debug/pprof/mutex" > $OUT/mutex.pb.gz &

echo "采 block profile..."
curl -s "http://${HOST}/debug/pprof/block" > $OUT/block.pb.gz &

echo "dump goroutines..."
curl -s "http://${HOST}/debug/pprof/goroutine?debug=2" > $OUT/goroutine.txt

wait
echo "分析:"
echo "  go tool pprof -http=:8081 $OUT/cpu.pb.gz"
echo "  go tool pprof -http=:8082 $OUT/mutex.pb.gz"
echo "  go tool pprof -http=:8083 $OUT/block.pb.gz"

