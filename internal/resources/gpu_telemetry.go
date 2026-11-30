package resources

import (
	"context"
	"encoding/csv"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type cudaTelemetry struct {
	executable           string
	inferenceDeviceName  string
	useFramebufferMemory bool
}

func (telemetry cudaTelemetry) Read(ctx context.Context) gpuSample {
	output := gpuCommand(ctx, telemetry.executable, "--query-gpu=name,utilization.gpu,memory.free", "--format=csv,noheader,nounits")
	return parseCUDA(output, telemetry.inferenceDeviceName, telemetry.useFramebufferMemory)
}

func detectGPUTelemetry(backend string, deviceCount int, deviceName string) gpuTelemetry {
	switch {
	case backend == "Metal" && runtime.GOOS == "darwin" && deviceCount == 1:
		return metalTelemetry{}
	case backend == "CUDA" && deviceCount == 1:
		if executable, err := exec.LookPath("nvidia-smi"); err == nil {
			return cudaTelemetry{
				executable:           executable,
				inferenceDeviceName:  deviceName,
				useFramebufferMemory: runtime.GOARCH == "amd64" || runtime.GOARCH == "386",
			}
		}
	}
	return nil
}

var metalUtilization = regexp.MustCompile(`"Device Utilization %"\s*=\s*([0-9]+)[,} ]`)

type metalTelemetry struct{}

func (metalTelemetry) Read(ctx context.Context) gpuSample {
	return parseMetal(gpuCommand(ctx, "/usr/sbin/ioreg", "-r", "-c", "IOAccelerator", "-d", "1"))
}

func parseMetal(output string) gpuSample {
	matches := metalUtilization.FindAllStringSubmatch(output, 2)
	if len(matches) != 1 {
		return unknownGPU
	}
	return gpuSample{parsePercent(matches[0][1]), unknownMetric}
}

func parseCUDA(output, deviceName string, useFramebufferMemory bool) gpuSample {
	rows, err := csv.NewReader(strings.NewReader(output)).ReadAll()
	if err != nil || len(rows) != 1 || len(rows[0]) != 3 {
		return unknownGPU
	}
	row := rows[0]
	if !strings.EqualFold(strings.TrimSpace(row[0]), strings.TrimSpace(deviceName)) {
		return unknownGPU
	}
	result := gpuSample{parsePercent(strings.TrimSpace(row[1])), unknownMetric}
	if useFramebufferMemory {
		if free, err := strconv.Atoi(strings.TrimSpace(row[2])); err == nil && free >= 0 {
			result.freeDedicatedMiB = free
		}
	}
	return result
}

func parsePercent(text string) int {
	value, err := strconv.Atoi(text)
	if err != nil || value < 0 || value > 100 {
		return unknownMetric
	}
	return value
}

func gpuCommand(ctx context.Context, command string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, command, args...).Output()
	if err != nil {
		return ""
	}
	return string(output)
}
