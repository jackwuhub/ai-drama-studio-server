//go:build !linux && (!darwin || !cgo)

package hostmetrics

func hostCPU() (cpuCounters, bool)       { return cpuCounters{}, false }
func hostMemory() (uint64, uint64, bool) { return 0, 0, false }
