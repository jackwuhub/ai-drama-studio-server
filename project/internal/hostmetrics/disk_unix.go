//go:build linux || darwin

package hostmetrics

import "golang.org/x/sys/unix"

// Report the filesystem containing the API working directory, not an
// aggregate of all mounted devices or the whole deployment cluster.
func hostDisk() (total, used uint64, ok bool) {
	var info unix.Statfs_t
	if err := unix.Statfs(".", &info); err != nil || info.Bsize <= 0 {
		return 0, 0, false
	}
	return diskUsage(info.Blocks, info.Bfree, uint64(info.Bsize))
}
