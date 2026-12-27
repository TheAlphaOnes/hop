//go:build linux || darwin

package machine

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/store"
)

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// gateLine lets a key start the hop gate and nothing else.
func gateLine(kind, id, pub string, expires time.Time) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if exe, err = store.RealPath(exe); err != nil {
		return "", err
	}
	exe = store.Lasting(exe)
	cmd := fmt.Sprintf("%s --home %s gate --%s %s", shellQuote(exe), shellQuote(store.Home), kind, id)
	if strings.ContainsAny(cmd, "\"\\\n\r") {
		return "", errors.New("hop's own path has a quote or backslash in it; move hop")
	}
	opts := "restrict"
	if !expires.IsZero() {
		opts += `,expiry-time="` + expires.Local().Format("20060102150405") + `"`
	}
	return fmt.Sprintf(`%s,command="%s" %s hop-%s-%s`, opts, cmd, pub, kind, id), nil
}

// editAuthorizedKeys drops the lines that end in one of the tags, and adds
// one. All other lines stay as they are. The caller holds the state lock.
func editAuthorizedKeys(path, add string, dropTags ...string) error {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		path = r
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSuffix(string(old), "\n"), "\n") {
		drop := false
		for _, tag := range dropTags {
			drop = drop || strings.HasSuffix(strings.TrimSpace(line), " "+tag)
		}
		if !drop {
			out = append(out, line)
		}
	}
	if len(old) == 0 {
		out = nil
	}
	if add != "" {
		out = append(out, add)
	}
	text := strings.Join(out, "\n")
	if text != "" {
		text += "\n"
	}
	// Another program may have changed the file since. Better to fail than to
	// take somebody's access away.
	if now, err := os.ReadFile(path); err == nil && !bytes.Equal(now, old) {
		return fmt.Errorf("%s changed in this moment; try again", path)
	}
	return store.WriteAtomic(path, []byte(text), mode)
}
