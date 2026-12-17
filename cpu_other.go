//go:build !unix

package monitoring

// 非 Unix 平台没有等价的 rusage 读数；runtime/metrics 的 CPU 类计数器仍可使用。
func processCPUTime() (float64, bool) { return 0, false }
