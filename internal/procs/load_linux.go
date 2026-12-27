package procs

import (
	"os"
	"strconv"
	"strings"
)

// Load is how many processes wanted a processor in the last minute. Android
// does not let an app read it.
func Load() (float64, bool) {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, false
	}
	first, _, _ := strings.Cut(string(b), " ")
	load, err := strconv.ParseFloat(first, 64)
	return load, err == nil
}
