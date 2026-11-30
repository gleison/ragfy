package resources

import (
	"context"
	"testing"
	"time"
)

type queuedGPUTelemetry struct {
	readings []gpuSample
}

func (telemetry *queuedGPUTelemetry) Read(_ context.Context) gpuSample {
	reading := telemetry.readings[0]
	telemetry.readings = telemetry.readings[1:]
	return reading
}

func TestGPUProfileReducesAndRestoresOffload(t *testing.T) {
	busy := gpuSample{90, -1}
	telemetry := &queuedGPUTelemetry{readings: []gpuSample{busy, busy}}
	profile := GPUProfile{configuredLayers: 12, telemetry: telemetry}
	layers, err := profile.Layers(t.Context())
	if err != nil || layers != 4 {
		t.Fatalf("layers = %d, error = %v", layers, err)
	}

	start := time.Now()
	quiet := gpuSample{35, -1}
	for _, check := range []struct {
		elapsed time.Duration
		sample  gpuSample
		want    int32
	}{
		{0, quiet, 4},
		{5 * time.Second, quiet, 4},
		{10 * time.Second, unknownGPU, 4},
		{15 * time.Second, quiet, 4},
		{25 * time.Second, quiet, 4},
		{35 * time.Second, quiet, 12},
	} {
		if got := profile.layersForReading(check.sample, start.Add(check.elapsed)); got != check.want {
			t.Fatalf("at %v with %+v: layers = %d, want %d", check.elapsed, check.sample, got, check.want)
		}
	}
}

func TestGPUProfileUnknownTelemetry(t *testing.T) {
	for _, check := range []struct{ configured, want int32 }{{-1, 8}, {6, 6}, {0, 0}} {
		profile := GPUProfile{configuredLayers: check.configured}
		layers, err := profile.Layers(t.Context())
		if err != nil || layers != check.want {
			t.Fatalf("configured = %d, layers = %d, error = %v", check.configured, layers, err)
		}
	}
}

func TestGPUProbeResults(t *testing.T) {
	metal := parseMetal(`"PerformanceStatistics"={"Device Utilization %"=91,"Renderer Utilization %"=35}`)
	if !metal.pressured() || metal.freeDedicatedMiB != -1 {
		t.Fatalf("Metal sample = %+v", metal)
	}
	if got := parseMetal(`"Device Utilization %"=10,"Device Utilization %"=0,`); got != unknownGPU {
		t.Fatalf("accepted ambiguous Metal sample: %+v", got)
	}
	cuda := parseCUDA("NVIDIA RTX, 30, 256\n", "NVIDIA RTX", true)
	if !cuda.pressured() {
		t.Fatalf("ignored low dedicated memory: %+v", cuda)
	}
	if got := parseCUDA("NVIDIA RTX, 30, 256\n", "NVIDIA RTX", false); !got.quiet() {
		t.Fatalf("counted shared memory as device pressure: %+v", got)
	}
	if got := parseCUDA("NVIDIA RTX, N/A, N/A\n", "NVIDIA RTX", true); got != unknownGPU {
		t.Fatalf("accepted unsupported CUDA metrics: %+v", got)
	}
}
