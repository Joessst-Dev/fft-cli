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

// forEach calls work(i) for every i in [0, count), on up to GOMAXPROCS goroutines.
//
// work must write only to the slot its index names (or take a lock): the callers
// collect each result into a pre-sized slice and assemble the view from it in
// index order afterwards, so the view never depends on which goroutine got
// there first.
func forEach(count int, work func(i int)) {
	workerCount := min(count, workers(0))
	if workerCount <= 1 {
		for i := range count {
			work(i)
		}
		return
	}
	var next atomic.Int64
	var waitGroup sync.WaitGroup
	for range workerCount {
		waitGroup.Go(func() {
			for {
				i := int(next.Add(1)) - 1
				if i >= count {
					return
				}
				work(i)
			}
		})
	}
	waitGroup.Wait()
}
