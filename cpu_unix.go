//go:build unix

package monitoring

import "syscall"

// processCPUTime 返回进程累计的用户态与内核态 CPU 秒数。rusage 由操作系统持续更新，
// 用于弥补 runtime/metrics 的 CPU 类计数器仅在 GC 时刷新的间隔。
func processCPUTime() (float64, bool) {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		return 0, false
	}
	return float64(usage.Utime.Sec) + float64(usage.Utime.Usec)/1e6 +
		float64(usage.Stime.Sec) + float64(usage.Stime.Usec)/1e6, true
}
