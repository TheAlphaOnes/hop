package procs

import (
	"encoding/binary"

	"golang.org/x/sys/unix"
)

// Load is how many processes wanted a processor in the last minute.
func Load() (float64, bool) {
	// struct loadavg: three fixed point numbers, and what one of them is 1.0.
	b, err := unix.SysctlRaw("vm.loadavg")
	if err != nil || len(b) < 24 {
		return 0, false
	}
	scale := binary.NativeEndian.Uint64(b[16:])
	if scale == 0 {
		return 0, false
	}
	return float64(binary.NativeEndian.Uint32(b)) / float64(scale), true
}
