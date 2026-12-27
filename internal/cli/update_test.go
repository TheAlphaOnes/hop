package cli

import (
	"strings"
	"testing"
)

func TestUpdateOnWindows(t *testing.T) {
	for exe, want := range map[string]string{
		"C:/Users/a/scoop/apps/hop/current/hop.exe":                                   "scoop update",
		"C:/Users/a/AppData/Local/Microsoft/WinGet/Packages/TheAlphaOnes.hop/hop.exe": "winget upgrade",
		"C:/tools/hop.exe": "releases/latest",
	} {
		if got := updateOnWindows(exe); !strings.Contains(got, want) {
			t.Errorf("%s: %s", exe, got)
		}
	}
}
