package jobflow

import (
	"sync"
	"testing"
)

func TestControllerPublishedZeroAllocAndConcurrent(t *testing.T) {
	c := New(nil)
	c.Bind(nil, "s1")
	first, second := c.Published(), c.Published()
	if first != second {
		t.Fatal("unchanged controller republished a new version")
	}
	if got := testing.AllocsPerRun(100, func() { _ = c.Published() }); got != 0 {
		t.Fatalf("idle Published read allocated %v times", got)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				v := c.Published()
				if v == nil {
					t.Error("nil published snapshot")
					return
				}
				_ = v.Value.Generation
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 50; j++ {
			c.Bind(nil, "s1")
		}
	}()
	wg.Wait()
}
