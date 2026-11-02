package other

import (
	"testing"
	"time"

	"github.com/bluele/gcache"
)

func Test_gcache(t *testing.T) {
	gc := gcache.New(100).LRU().Expiration(time.Hour).Build()
	v, err := gc.Get("key")
	if err != nil {
		t.Logf("err: %v", err)
	}
	t.Logf("v: %v", v)
}
