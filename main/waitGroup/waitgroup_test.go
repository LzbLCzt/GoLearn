package waitGroup

import (
	"sync"
	"testing"
	"time"
)

// 测试 wg.Wait执行后，再执行 wg.Add 是否会panic
func TestWait(t *testing.T) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		time.Sleep(3 * time.Second)
		wg.Add(1) // Wait 已经调用且正在阻塞，这里 Add 完全没问题
		defer wg.Done()
		// do work
	}()

	wg.Wait()
}
