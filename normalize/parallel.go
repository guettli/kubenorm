package normalize

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// parallelFor calls fn(i) for i in [0, n) on up to GOMAXPROCS goroutines and
// returns the error of the lowest index that failed. After the first error
// it starts no further index; the indices below it were started already, so
// the result is the same as if all had run. Results must be stored by index
// to keep the order deterministic.
func parallelFor(n int, fn func(i int) error) error {
	workers := min(runtime.GOMAXPROCS(0), n)
	if workers <= 1 {
		return sequentialFor(n, fn)
	}

	errs := make([]error, n)
	next := make(chan int)

	var (
		wg     sync.WaitGroup
		failed atomic.Bool
	)

	for range workers {
		wg.Go(func() {
			for i := range next {
				errs[i] = fn(i)
				if errs[i] != nil {
					failed.Store(true)
				}
			}
		})
	}

	for i := range n {
		if failed.Load() {
			break
		}

		next <- i
	}

	close(next)
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			return err
		}
	}

	return nil
}

func sequentialFor(n int, fn func(i int) error) error {
	for i := range n {
		err := fn(i)
		if err != nil {
			return err
		}
	}

	return nil
}
