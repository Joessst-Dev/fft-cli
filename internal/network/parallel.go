package network

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// workers is how many goroutines a view spreads independent work over. A
// variable so that a spec can run the same view serially and in parallel and
// hold the two byte for byte equal.
var workers = runtime.GOMAXPROCS

// forEach calls fn(i) for every i in [0, n), on up to GOMAXPROCS goroutines.
//
// fn must write only to the slot its index names (or take a lock): the callers
// collect each result into a pre-sized slice and assemble the view from it in
// index order afterwards, so the view never depends on which goroutine got
// there first.
func forEach(n int, fn func(i int)) {
	w := min(n, workers(0))
	if w <= 1 {
		for i := range n {
			fn(i)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for range w {
		wg.Go(func() {
			for {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				fn(i)
			}
		})
	}
	wg.Wait()
}
