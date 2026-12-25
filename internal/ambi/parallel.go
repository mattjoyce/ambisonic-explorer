package ambi

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync"
)

// fanOut runs do(ctx, w, i) for every job i from 0 to n-1 on up to workers
// goroutines; w is the worker's number, for buffers of its own. It is the
// supervisor for the jobs: the first error cancels the rest and is
// returned, and a panic in a job comes back as an error, since nothing above
// a goroutine could restart it (docs/decisions.md, "R0.4 · Second review
// (Opus)"). It returns when every worker has stopped.
func fanOut(ctx context.Context, workers, n int, do func(ctx context.Context, w, i int) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	next := make(chan int)
	var wg sync.WaitGroup
	for w := range max(min(workers, n), 1) {
		wg.Go(func() {
			for i := range next {
				if err := guarded(ctx, w, i, do); err != nil {
					cancel(err)
					return
				}
			}
		})
	}
feed:
	for i := range n {
		select {
		case next <- i:
		case <-ctx.Done():
			break feed
		}
	}
	close(next)
	wg.Wait()
	return context.Cause(ctx)
}

// guarded runs one job, turning a panic into an error that says it is a bug.
func guarded(ctx context.Context, w, i int, do func(ctx context.Context, w, i int) error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("job %d stopped on a bug in ambix (please report this message): %v\n%s", i, v, debug.Stack())
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	return do(ctx, w, i)
}
