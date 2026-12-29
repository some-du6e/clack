//go:build darwin && !ios

package app

/*
#include <libproc.h>
#include <unistd.h>
#include <time.h>
static int probeUsage(unsigned long long *ins, unsigned long long *cyc, unsigned long long *ns) {
	struct rusage_info_v4 r;
	if (proc_pid_rusage(getpid(), RUSAGE_INFO_V4, (rusage_info_t *)&r) != 0) return -1;
	*ins = r.ri_instructions; *cyc = r.ri_cycles; *ns = r.ri_user_time + r.ri_system_time;
	return 0;
}
static long long probeThreadNS(void) { return (long long)clock_gettime_nsec_np(CLOCK_THREAD_CPUTIME_ID); }
*/
import "C"

import "time"

// ProbeThreadCPU is the CPU time the calling thread has had.
func ProbeThreadCPU() time.Duration { return time.Duration(C.probeThreadNS()) }

// ProbeUsage is the process's instructions and cycles so far.
func ProbeUsage() (ins, cyc uint64) {
	var i, c, n C.ulonglong
	if C.probeUsage(&i, &c, &n) != 0 {
		return 0, 0
	}
	return uint64(i), uint64(c)
}
