package main

import (
	"fmt"
	"math/rand"
	"testing"
	"time"
)

func TestBasic(t *testing.T) {
	const (
		callsPerSecond = 400
		totalSeconds   = 100
	)

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for second := 1; second <= totalSeconds; second++ {
		counts := make(map[int]int)
		for i := 0; i < callsPerSecond; i++ {
			counts[rand.Intn(4)]++
		}
		fmt.Printf("第 %d 秒统计结果: 0 出现 %d 次, 1 出现 %d 次，2 出现 %d 次, 3 出现 %d 次\n", second, counts[0], counts[1], counts[2], counts[3])
		<-ticker.C
	}
}
