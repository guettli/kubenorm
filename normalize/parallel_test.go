package normalize

import (
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
)

func TestParallelFor(t *testing.T) {
	t.Parallel()

	const n = 10000

	for _, tc := range []struct {
		name    string
		failAt  []int
		wantErr string
	}{
		{name: "no error"},
		{name: "lowest failing index wins", failAt: []int{n - 1, 7, 3}, wantErr: "index 3"},
		{name: "first index fails", failAt: []int{0}, wantErr: "index 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fail := map[int]bool{}
			for _, i := range tc.failAt {
				fail[i] = true
			}

			var calls atomic.Int64

			err := parallelFor(n, func(i int) error {
				calls.Add(1)

				if fail[i] {
					return fmt.Errorf("index %d", i)
				}

				return nil
			})

			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatal(err)
			case tc.wantErr == "":
				if calls.Load() != n {
					t.Fatalf("%d calls, want %d", calls.Load(), n)
				}
			case err == nil || err.Error() != tc.wantErr:
				t.Fatalf("got %v, want %s", err, tc.wantErr)
			case calls.Load() == n:
				// Stops early: after an error, no further index starts.
				t.Fatalf("all %d indices ran despite the error", n)
			}
		})
	}
}

func TestSequentialForStops(t *testing.T) {
	t.Parallel()

	calls := 0

	err := sequentialFor(5, func(i int) error {
		calls++

		if i == 1 {
			return errors.New("stop")
		}

		return nil
	})
	if err == nil || calls != 2 {
		t.Fatalf("got %v after %d calls, want an error after 2", err, calls)
	}
}
