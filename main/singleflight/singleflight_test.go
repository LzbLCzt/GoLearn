package singleflight

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"golang.org/x/sync/singleflight"
)

type Data struct {
	Name string
}

func TestSingleflight(t *testing.T) {
	var g singleflight.Group
	var wg sync.WaitGroup

	results := make([]*Data, 10)

	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			v, _, _ := g.Do("key1", func() (interface{}, error) {
				time.Sleep(100 * time.Millisecond)
				return &Data{Name: "test"}, nil
			})
			//results[idx] = v.(*Data)
			tmp := v.(*Data)
			cloned := *tmp
			results[idx] = &cloned
		}(i)
	}

	wg.Wait()

	// 检查是否都是同一个指针
	for i := 1; i < 10; i++ {
		fmt.Printf("results[0] == results[%d]: %v\n", i, results[0] == results[i])
	}
}
