package resources

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestThreadBudget(t *testing.T) {
	before := hostSample{cpuTotal: 100, cpuIdle: 50}
	for _, test := range []struct {
		name          string
		after         hostSample
		ceiling, want int32
	}{
		{"idle", hostSample{200, 150, 25}, 0, 4},
		{"busy", hostSample{200, 70, 25}, 0, 1},
		{"ceiling", hostSample{200, 150, 25}, 2, 2},
		{"missing CPU", hostSample{0, 0, 25}, 0, 1},
		{"missing memory", hostSample{200, 150, -1}, 0, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := threadBudget(before, test.after, test.ceiling, 8); got != test.want {
				t.Fatalf("threads = %d, want %d", got, test.want)
			}
		})
	}
}

func TestGenerationWaitsForStableMemoryRecovery(t *testing.T) {
	// Recovery is interrupted once before three sustained recovery readings.
	readings := []int{4, 8, 7, 8, 9, 8}
	var calls, waits int
	sample := func(context.Context) hostSample {
		calls++
		return hostSample{uint64(calls), uint64(calls), readings[(calls-1)/2]}
	}
	sleep := func(_ context.Context, delay time.Duration) error {
		if delay == 2*time.Second {
			waits++
		}
		return nil
	}
	threads, err := generationThreads(t.Context(), 2, 8, sample, sleep)
	if err != nil || threads != 2 || waits != 5 {
		t.Fatalf("threads = %d, waits = %d, error = %v", threads, waits, err)
	}
}

func TestGenerationWaitCanBeCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sample := func(context.Context) hostSample { return hostSample{availableMemoryPercent: 4} }
	sleep := func(ctx context.Context, delay time.Duration) error {
		if delay == 2*time.Second {
			cancel()
		}
		return ctx.Err()
	}
	_, err := generationThreads(ctx, 0, 8, sample, sleep)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancellation", err)
	}
}
