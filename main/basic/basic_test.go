package basic

import (
	"testing"
)

type instanceItem struct {
	ip   string
	port int
}

func TestBasic(t *testing.T) {
	m := make(map[*instanceItem]float64, 2)

	i := &instanceItem{
		ip:   "127.0.0.1",
		port: 8080,
	}

	_, ok := m[i]
	if !ok {
		t.Logf("not found")
	} else {
		t.Logf("found")
	}
}
