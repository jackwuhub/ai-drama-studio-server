// Package hostmetrics samples the local API node, independently of business
// statistics and without launching shell commands or exposing /proc content.
package hostmetrics

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Snapshot struct {
	Scope            string    `json:"scope"`
	SampledAt        time.Time `json:"sampled_at,omitzero"`
	CPUPercent       *float64  `json:"cpu_percent,omitempty"`
	MemoryTotalBytes *uint64   `json:"memory_total_bytes,omitempty"`
	MemoryUsedBytes  *uint64   `json:"memory_used_bytes,omitempty"`
	MemoryPercent    *float64  `json:"memory_percent,omitempty"`
	DiskTotalBytes   *uint64   `json:"disk_total_bytes,omitempty"`
	DiskUsedBytes    *uint64   `json:"disk_used_bytes,omitempty"`
	DiskPercent      *float64  `json:"disk_percent,omitempty"`
}

const sampleInterval = 5 * time.Second

type Sampler struct {
	mu     sync.RWMutex
	latest Snapshot
}

func (s *Sampler) Read(now time.Time) Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := s.latest
	if out.SampledAt.IsZero() || now.Sub(out.SampledAt) > 3*sampleInterval {
		return Snapshot{Scope: "local_host"}
	}
	return out
}

func (s *Sampler) Run(ctx context.Context) {
	ticker := time.NewTicker(sampleInterval)
	defer ticker.Stop()
	var previous cpuCounters
	for ctx.Err() == nil {
		out := Snapshot{Scope: "local_host"}
		if next, ok := hostCPU(); ok {
			out.CPUPercent = cpuPercent(previous, next)
			previous = next
		} else {
			previous = cpuCounters{}
		}
		if total, used, ok := hostMemory(); ok {
			percent := 100 * float64(used) / float64(total)
			out.MemoryTotalBytes, out.MemoryUsedBytes, out.MemoryPercent = &total, &used, &percent
		}
		if total, used, ok := hostDisk(); ok {
			percent := 100 * float64(used) / float64(total)
			out.DiskTotalBytes, out.DiskUsedBytes, out.DiskPercent = &total, &used, &percent
		}
		if out.CPUPercent != nil || out.MemoryPercent != nil || out.DiskPercent != nil {
			out.SampledAt = time.Now().UTC()
		}
		s.mu.Lock()
		s.latest = out
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func diskUsage(blocks, free, blockSize uint64) (total, used uint64, ok bool) {
	if blocks == 0 || blockSize == 0 || free > blocks || blocks > ^uint64(0)/blockSize {
		return 0, 0, false
	}
	return blocks * blockSize, (blocks - free) * blockSize, true
}

type cpuCounters struct{ total, idle uint64 }

func parseCPU(raw string) (cpuCounters, bool) {
	line, _, _ := strings.Cut(raw, "\n")
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return cpuCounters{}, false
	}
	var c cpuCounters
	// guest/guest_nice are already included in user/nice, respectively.
	for i, field := range fields[1:min(len(fields), 9)] {
		n, err := strconv.ParseUint(field, 10, 64)
		if err != nil || n > ^uint64(0)-c.total {
			return cpuCounters{}, false
		}
		c.total += n
		if i == 3 || i == 4 { // idle + iowait
			c.idle += n
		}
	}
	return c, c.total != 0
}

func cpuPercent(previous, current cpuCounters) *float64 {
	if previous.total == 0 || current.total <= previous.total || current.idle < previous.idle {
		return nil
	}
	total, idle := current.total-previous.total, current.idle-previous.idle
	if idle > total {
		return nil
	}
	value := 100 * float64(total-idle) / float64(total)
	return &value
}

func parseMemory(raw string) (total, used uint64, ok bool) {
	var available uint64
	var seenTotal, seenAvailable bool
	for line := range strings.SplitSeq(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[2] != "kB" || fields[0] != "MemTotal:" && fields[0] != "MemAvailable:" {
			continue
		}
		n, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil || n > ^uint64(0)/1024 {
			return 0, 0, false
		}
		switch fields[0] {
		case "MemTotal:":
			total, seenTotal = n*1024, true
		case "MemAvailable:":
			available, seenAvailable = n*1024, true
		}
	}
	if !seenTotal || !seenAvailable || total == 0 || available > total {
		return 0, 0, false
	}
	return total, total - available, true
}
