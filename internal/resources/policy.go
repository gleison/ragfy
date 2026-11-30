package resources

import (
	"context"
	"log"
	"runtime"
	"time"
)

const (
	unknownMetric                   = -1
	minimumAvailableMemoryPercent   = 5
	recoveredAvailableMemoryPercent = 8
	requiredMemoryRecoveryReadings  = 3
	generationShareOfIdleCPU        = 0.5
)

type hostSample struct {
	cpuTotal, cpuIdle      uint64
	availableMemoryPercent int
}

func GenerationThreads(ctx context.Context, ceiling int32) (int32, error) {
	return generationThreads(ctx, ceiling, runtime.GOMAXPROCS(0), sampleHost, wait)
}

func generationThreads(ctx context.Context, ceiling int32, cores int, sample func(context.Context) hostSample, sleep func(context.Context, time.Duration) error) (int32, error) {
	consecutiveRecoveryReadings := 0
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
		availablePercent := after.availableMemoryPercent
		if !waiting && availablePercent >= 0 && availablePercent < minimumAvailableMemoryPercent {
			waiting = true
			log.Printf("local generation: waiting for host memory headroom available_pct=%d", availablePercent)
		}
		if !waiting {
			return threadBudget(before, after, ceiling, cores), nil
		}
		if availablePercent >= recoveredAvailableMemoryPercent {
			consecutiveRecoveryReadings++
			if consecutiveRecoveryReadings == requiredMemoryRecoveryReadings {
				log.Printf("local generation: resumed after memory pressure available_pct=%d", availablePercent)
				return threadBudget(before, after, ceiling, cores), nil
			}
		} else {
			consecutiveRecoveryReadings = 0
		}
		if availablePercent < 0 {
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
			estimatedIdleCores := float64(cores) * float64(idle) / float64(total)
			threads = max(1, int(estimatedIdleCores*generationShareOfIdleCPU))
		}
	}
	if after.availableMemoryPercent < 0 {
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
