//go:build linux || darwin

package procs

import "testing"

func TestLoad(t *testing.T) {
	load, known := Load()
	if !known || load < 0 || load > 10000 {
		t.Fatal(load, known)
	}
	t.Log(load)
}
