//go:build cgo

package hostmetrics

/*
#include <stdint.h>
#include <mach/mach.h>
#include <sys/sysctl.h>

static int read_cpu(uint64_t *total, uint64_t *idle) {
    host_cpu_load_info_data_t cpu;
    mach_msg_type_number_t count = HOST_CPU_LOAD_INFO_COUNT;
    host_t host = mach_host_self();
    kern_return_t rc = host_statistics(host, HOST_CPU_LOAD_INFO, (host_info_t)&cpu, &count);
    mach_port_deallocate(mach_task_self(), host);
    if (rc != KERN_SUCCESS || count < HOST_CPU_LOAD_INFO_COUNT) return 0;
    *total = 0;
    for (int i = 0; i < CPU_STATE_MAX; ++i) *total += cpu.cpu_ticks[i];
    *idle = cpu.cpu_ticks[CPU_STATE_IDLE];
    return *total != 0;
}

static int read_memory(uint64_t *total, uint64_t *used) {
    size_t size = sizeof(*total);
    if (sysctlbyname("hw.memsize", total, &size, NULL, 0) != 0 || size != sizeof(*total) || *total == 0) return 0;
    vm_statistics64_data_t vm;
    mach_msg_type_number_t count = HOST_VM_INFO64_COUNT;
    vm_size_t page_size;
    host_t host = mach_host_self();
    kern_return_t rc = host_statistics64(host, HOST_VM_INFO64, (host_info64_t)&vm, &count);
    kern_return_t page_rc = host_page_size(host, &page_size);
    mach_port_deallocate(mach_task_self(), host);
    if (rc != KERN_SUCCESS || page_rc != KERN_SUCCESS || count < HOST_VM_INFO64_COUNT || !page_size) return 0;
    // As in Activity Monitor: wired, non-purgeable anonymous memory and the
    // compressor's actual physical pages; omit file cache and purgeable pages.
    uint64_t anonymous = vm.internal_page_count;
    if (vm.purgeable_count > anonymous) return 0;
    uint64_t pages = anonymous - vm.purgeable_count + vm.wire_count + vm.compressor_page_count;
    if (pages > *total / page_size) return 0;
    *used = pages * page_size;
    return 1;
}
*/
import "C"

func hostCPU() (cpuCounters, bool) {
	var total, idle C.uint64_t
	ok := C.read_cpu(&total, &idle) != 0
	return cpuCounters{total: uint64(total), idle: uint64(idle)}, ok
}

func hostMemory() (uint64, uint64, bool) {
	var total, used C.uint64_t
	ok := C.read_memory(&total, &used) != 0
	return uint64(total), uint64(used), ok
}
