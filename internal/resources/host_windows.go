package resources

import (
	"context"
	"syscall"
	"unsafe"
)

var (
	kernel32             = syscall.NewLazyDLL("kernel32.dll")
	getSystemTimes       = kernel32.NewProc("GetSystemTimes")
	globalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
)

type memoryStatus struct {
	length, load                                                       uint32
	totalPhysical, availablePhysical, totalPageFile, availablePageFile uint64
	totalVirtual, availableVirtual, availableExtendedVirtual           uint64
}

func sampleHost(_ context.Context) hostSample {
	result := hostSample{availableMemoryPercent: unknownMetric}
	var idle, kernel, user syscall.Filetime
	if ok, _, _ := getSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user))); ok != 0 {
		result.cpuIdle = filetimeTicks(idle)
		result.cpuTotal = filetimeTicks(kernel) + filetimeTicks(user)
	}
	var memory memoryStatus
	memory.length = uint32(unsafe.Sizeof(memory))
	if ok, _, _ := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&memory))); ok != 0 && memory.totalPhysical > 0 {
		result.availableMemoryPercent = int(memory.availablePhysical * 100 / memory.totalPhysical)
	}
	return result
}

func filetimeTicks(value syscall.Filetime) uint64 {
	return uint64(value.HighDateTime)<<32 | uint64(value.LowDateTime)
}
