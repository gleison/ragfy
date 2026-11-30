package resources

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"strconv"
	"strings"
)

func sampleHost(_ context.Context) hostSample {
	result := hostSample{availableMemoryPercent: unknownMetric}
	if stat, err := os.ReadFile("/proc/stat"); err == nil {
		line, _, _ := strings.Cut(string(stat), "\n")
		fields := strings.Fields(line)
		if len(fields) >= 9 && fields[0] == "cpu" {
			for i, field := range fields[1:9] {
				value, err := strconv.ParseUint(field, 10, 64)
				if err != nil {
					result.cpuTotal, result.cpuIdle = 0, 0
					break
				}
				result.cpuTotal += value
				if i == 3 {
					result.cpuIdle = value
				}
			}
		}
	}
	if meminfo, err := os.ReadFile("/proc/meminfo"); err == nil {
		result.availableMemoryPercent = linuxAvailableMemoryPercent(meminfo)
	}
	return result
}

func linuxAvailableMemoryPercent(meminfo []byte) int {
	scanner := bufio.NewScanner(bytes.NewReader(meminfo))
	var total uint64
	var available uint64
	var hasAvailable bool
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total, _ = strconv.ParseUint(fields[1], 10, 64)
		case "MemAvailable:":
			value, err := strconv.ParseUint(fields[1], 10, 64)
			available, hasAvailable = value, err == nil
		}
	}
	if total == 0 || !hasAvailable || available > total {
		return unknownMetric
	}
	return int(available * 100 / total)
}
