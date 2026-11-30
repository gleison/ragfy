package resources

import (
	"context"
	"log"
	"time"
)

type gpuSample struct {
	utilizationPercent int
	freeDedicatedMiB   int
}

var unknownGPU = gpuSample{unknownMetric, unknownMetric}

const (
	busyGPUPercent                    = 85
	quietGPUPercent                   = 55
	lowDedicatedMemoryMiB             = 512
	recoveredDedicatedMemoryMiB       = 1024
	maxLayersUnderPressure      int32 = 4
	requiredQuietReadings             = 3
	minimumQuietReadingInterval       = 10 * time.Second
	ConservativeGPULayers       int32 = 8
)

type gpuTelemetry interface {
	Read(context.Context) gpuSample
}

type GPUProfile struct {
	configuredLayers      int32
	telemetry             gpuTelemetry
	reducedForPressure    bool
	automaticOffloadReady bool
	quietReadings         int
	lastQuietReading      time.Time
}

func NewGPUProfile(backend string, deviceCount int, deviceName string, configuredLayers int32) *GPUProfile {
	profile := &GPUProfile{configuredLayers: configuredLayers}
	if configuredLayers != 0 {
		profile.telemetry = detectGPUTelemetry(backend, deviceCount, deviceName)
	}
	return profile
}

func (p *GPUProfile) Layers(ctx context.Context) (int32, error) {
	if p.telemetry == nil {
		return p.layersForReading(unknownGPU, time.Now()), ctx.Err()
	}
	sample := p.telemetry.Read(ctx)
	if !p.reducedForPressure && sample.pressured() {
		log.Print("local generation: waiting briefly for GPU headroom")
		if err := wait(ctx, time.Second); err != nil {
			return 0, err
		}
		sample = p.telemetry.Read(ctx)
		if sample.pressured() {
			p.reducedForPressure = true
		}
	}
	return p.layersForReading(sample, time.Now()), ctx.Err()
}

func (p *GPUProfile) layersForReading(sample gpuSample, now time.Time) int32 {
	if p.configuredLayers == 0 {
		return 0
	}
	if p.reducedForPressure || (p.configuredLayers < 0 && !p.automaticOffloadReady) {
		if !sample.quiet() {
			p.quietReadings = 0
		} else if p.quietReadings == 0 || now.Sub(p.lastQuietReading) >= minimumQuietReadingInterval {
			p.quietReadings++
			p.lastQuietReading = now
			if p.quietReadings == requiredQuietReadings {
				p.reducedForPressure = false
				p.automaticOffloadReady = true
				p.quietReadings = 0
				return p.configuredLayers
			}
		}
		if p.reducedForPressure {
			if p.configuredLayers < 0 {
				return maxLayersUnderPressure
			}
			return min(maxLayersUnderPressure, p.configuredLayers/2)
		}
		return ConservativeGPULayers
	}
	if p.configuredLayers < 0 && sample.utilizationPercent < 0 {
		p.automaticOffloadReady = false
		return ConservativeGPULayers
	}
	return p.configuredLayers
}

func (s gpuSample) pressured() bool {
	return s.utilizationPercent >= busyGPUPercent || (s.freeDedicatedMiB >= 0 && s.freeDedicatedMiB < lowDedicatedMemoryMiB)
}

func (s gpuSample) quiet() bool {
	return s.utilizationPercent >= 0 && s.utilizationPercent <= quietGPUPercent && (s.freeDedicatedMiB < 0 || s.freeDedicatedMiB >= recoveredDedicatedMemoryMiB)
}
