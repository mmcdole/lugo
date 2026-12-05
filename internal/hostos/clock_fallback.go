//go:build !aix && !android && !darwin && !dragonfly && !freebsd && !illumos && !ios && !linux && !netbsd && !openbsd && !solaris && !windows

package hostos

// ProcessCPUSeconds returns the current process's CPU time in seconds when the
// platform supports querying it directly.
func ProcessCPUSeconds() (float64, bool) {
	return 0, false
}
