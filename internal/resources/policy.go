// Package resources controls the admission and CPU parallelism of local inference.
package resources

import (
	"context"
	"log"
	"runtime"
	"time"
)

type hostSample struct {
	cpuTotal, cpuIdle uint64
	memoryAvailable   int // Percent, or -1 when unavailable.
}

// GenerationThreads waits for memory headroom before admitting a generation call.
// A positive ceiling further limits the thread budget.
func GenerationThreads(ctx context.Context, ceiling int32) (int32, error) {
	return generationThreads(ctx, ceiling, runtime.GOMAXPROCS(0), sampleHost, wait)
}

func generationThreads(ctx context.Context, ceiling int32, cores int, sample func(context.Context) hostSample, sleep func(context.Context, time.Duration) error) (int32, error) {
	recoverySamples := 0
	waiting := false
	for {
		before := sample(ctx)
		if err := sleep(ctx, 200*time.Millisecond); err != nil {
			return 0, err
		}
		after := sample(ctx)
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		available := after.memoryAvailable
		if !waiting && available >= 0 && available < 5 {
			waiting = true
			log.Printf("local generation: waiting for host memory headroom available_pct=%d", available)
		}
		if !waiting {
			return threadBudget(before, after, ceiling, cores), nil
		}
		if available >= 8 {
			recoverySamples++
			if recoverySamples == 3 {
				log.Printf("local generation: resumed after memory pressure available_pct=%d", available)
				return threadBudget(before, after, ceiling, cores), nil
			}
		} else {
			recoverySamples = 0
		}
		if available < 0 {
			log.Print("local generation: memory telemetry unavailable; resuming with one CPU thread")
			return 1, nil
		}
		if err := sleep(ctx, 2*time.Second); err != nil {
			return 0, err
		}
	}
}

func threadBudget(before, after hostSample, ceiling int32, cores int) int32 {
	threads := 1
	if after.cpuTotal > before.cpuTotal && after.cpuIdle >= before.cpuIdle {
		total := after.cpuTotal - before.cpuTotal
		idle := after.cpuIdle - before.cpuIdle
		if idle <= total {
			// Leave at least half the observed spare capacity to other work.
			threads = max(1, int(float64(cores)*float64(idle)/float64(total)/2))
		}
	}
	if after.memoryAvailable < 0 {
		threads = 1
	}
	if ceiling > 0 {
		threads = min(threads, int(ceiling))
	}
	return int32(threads)
}

func wait(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
