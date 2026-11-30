//go:build !linux && !windows && (!darwin || !cgo)

package resources

import "context"

func sampleHost(_ context.Context) hostSample {
	return hostSample{availableMemoryPercent: unknownMetric}
}
