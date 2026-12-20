//go:build !linux && !darwin

package hostmetrics

func hostDisk() (total, used uint64, ok bool) { return 0, 0, false }
