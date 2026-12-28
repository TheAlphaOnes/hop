//go:build linux || darwin

package machine

import (
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStartFile(t *testing.T) {
	for _, system := range []string{"darwin", "linux"} {
		f := serveService.fileIn(t.TempDir(), system)
		if was, err := f.remove(); was || err != nil {
			t.Fatal(system, was, err)
		}
		for _, text := range []string{"old", "new"} { // a second share changes it
			if err := f.write(text); err != nil {
				t.Fatal(system, err)
			}
		}
		read := f.path
		if f.enabled != "" {
			read = f.enabled
		}
		if b, err := os.ReadFile(read); string(b) != "new" {
			t.Fatal(system, string(b), err)
		}
		if was, err := f.remove(); !was || err != nil {
			t.Fatal(system, was, err)
		}
		if left, _ := filepath.Glob(filepath.Dir(read) + "/*"); len(left) > 0 {
			t.Fatal(system, left)
		}
	}
}

// A path must stay one word, and can't add settings of its own.
func TestStartFileQuotes(t *testing.T) {
	path := "/a b/<\"&%h$HOME\nExecStartPre=x"
	unit := systemdText(serveService, []string{path, "serve"}, "/x:/y%")
	if !strings.Contains(unit, `ExecStart="/a b/<\"&%%h$$HOME\nExecStartPre=x" "serve"`+"\n") {
		t.Error(unit)
	}
	if !strings.Contains(unit, `Environment="PATH=/x:/y%%"`+"\n") {
		t.Error(unit)
	}
	var found bool
	d := xml.NewDecoder(strings.NewReader(launchdText(serveService, []string{path, "serve"}, "/x", "/log")))
	for {
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if c, ok := token.(xml.CharData); ok && string(c) == path {
			found = true
		}
	}
	if !found {
		t.Error("the path is not what it was")
	}
}
