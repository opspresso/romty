package daemon

import (
	"sync"
	"testing"
)

func TestConcurrentRefreshPreservesFetch(t *testing.T) {
	s := newSubscriptions()
	for round := range 1000 {
		s.requestRefresh(false)
		start := make(chan struct{})
		var writers sync.WaitGroup
		for _, fetch := range []bool{true, false, false} {
			writers.Go(func() {
				<-start
				s.requestRefresh(fetch)
			})
		}
		close(start)
		writers.Wait()
		select {
		case fetch := <-s.refresh:
			if !fetch {
				t.Fatalf("round %d: plain read replaced fetch", round)
			}
		default:
			t.Fatalf("round %d: missing refresh", round)
		}
	}
}
