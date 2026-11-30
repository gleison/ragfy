//go:build cgo

package resources

/*
#include <mach/mach.h>
#include <mach/host_info.h>

static int cpu_ticks(host_cpu_load_info_data_t *ticks) {
	mach_port_t host = mach_host_self();
	mach_msg_type_number_t count = HOST_CPU_LOAD_INFO_COUNT;
	kern_return_t result = host_statistics(host, HOST_CPU_LOAD_INFO, (host_info_t)ticks, &count);
	mach_port_deallocate(mach_task_self(), host);
	return result;
}
*/
import "C"

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func sampleHost(ctx context.Context) hostSample {
	result := hostSample{availableMemoryPercent: unknownMetric}
	var ticks C.host_cpu_load_info_data_t
	if C.cpu_ticks(&ticks) == C.KERN_SUCCESS {
		for _, value := range ticks.cpu_ticks {
			result.cpuTotal += uint64(value)
		}
		result.cpuIdle = uint64(ticks.cpu_ticks[C.CPU_STATE_IDLE])
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, "/usr/bin/memory_pressure", "-Q").Output(); err == nil {
		_, value, found := strings.Cut(string(output), "System-wide memory free percentage:")
		if found {
			percent, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(value), "%"))
			if err == nil && percent >= 0 && percent <= 100 {
				result.availableMemoryPercent = percent
			}
		}
	}
	return result
}
