//go:build linux || darwin

package machine

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/store"
)

// To start by itself, hop only leaves a file where the system looks for it:
// launchd at the next login, systemd at the next start. What runs now stays.

const launchdLabel = "io.github.thealphaones.hop"

// service is one thing that the system starts.
type service struct{ unit, label, what string }

var (
	serveService = service{"hop.service", launchdLabel, "hop: lets paired computers in"}
	jobsService  = service{"hop-jobs.service", launchdLabel + ".jobs", "hop: starts jobs again after a restart"}
)

// startFile is what the system reads. enabled is a link to it, for systemd.
type startFile struct{ path, enabled string }

func (s service) fileIn(home, system string) startFile {
	if system == "darwin" {
		return startFile{path: filepath.Join(home, "Library", "LaunchAgents", s.label+".plist")}
	}
	units := filepath.Join(home, ".config", "systemd", "user")
	return startFile{filepath.Join(units, s.unit), filepath.Join(units, "default.target.wants", s.unit)}
}

func (f startFile) write(text string) error {
	if err := os.MkdirAll(filepath.Dir(f.path), 0o755); err != nil {
		return err
	}
	if err := store.WriteAtomic(f.path, []byte(text), 0o644); err != nil || f.enabled == "" {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.enabled), 0o755); err != nil {
		return err
	}
	if err := os.Symlink(f.path, f.enabled); !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

// remove says whether there was one.
func (f startFile) remove() (bool, error) {
	if f.enabled != "" {
		if err := os.Remove(f.enabled); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	err := os.Remove(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// usualHome is the home folder of the user, if hop's files are at their usual
// place in it. Only that hop starts by itself: there is one for each user.
func usualHome() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	usual, err := store.RealPath(filepath.Join(home, ".hop"))
	return home, err == nil && usual == store.Home
}

// Autostart lets the system start hop serve, and says when it will.
func Autostart(listen string) (when string, err error) {
	set, err := LoadSettings()
	if err != nil {
		return "", err
	}
	args := []string{"serve"}
	if listen != set.Get("listen") { // else the setting can still change
		args = append(args, "--listen", listen)
	}
	return autostart(set, serveService, args)
}

// autostartJobs lets the system start the jobs again that wait for that.
func autostartJobs() error {
	set, err := LoadSettings()
	if err != nil {
		return err
	}
	_, err = autostart(set, jobsService, []string{"again"})
	return err
}

func autostart(set settings, s service, args []string) (when string, err error) {
	if set.Get("autostart") == "off" {
		return "", errors.New("`hop config autostart` is off")
	}
	home, ok := usualHome()
	if !ok {
		return "", errors.New("hop only starts by itself with its usual folder, ~/.hop")
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if exe, err = store.RealPath(exe); err != nil {
		return "", err
	}
	args = append([]string{store.Lasting(exe), "--home", store.Home}, args...)
	file := s.fileIn(home, runtime.GOOS)
	if runtime.GOOS == "darwin" {
		return "when you log in", file.write(launchdText(s, args, os.Getenv("PATH"), serveLogPath()))
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return "", errors.New("this system has no systemd that could do it")
	}
	if err := file.write(systemdText(s, args, os.Getenv("PATH"))); err != nil {
		return "", err
	}
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	if !lingers(u.Username) {
		return "when you log in; to start with the machine, run: sudo loginctl enable-linger " + u.Username, nil
	}
	return "with the machine", nil
}

// StartsAgain says whether the system starts hop serve by itself.
func StartsAgain() bool {
	home, ok := usualHome()
	if !ok {
		return false
	}
	_, err := os.Stat(serveService.fileIn(home, runtime.GOOS).path)
	return err == nil
}

// NoAutostart leaves alone what runs now.
func NoAutostart() error {
	return errors.Join(removeAutostartOf(serveService), removeAutostartOf(jobsService))
}

func removeAutostartOf(s service) error {
	_, err := s.remove()
	return err
}

// remove says whether the system would have started it.
func (s service) remove() (bool, error) {
	home, ok := usualHome()
	if !ok {
		return false, nil
	}
	return s.fileIn(home, runtime.GOOS).remove()
}

// lingers makes systemd start what belongs to the user before a login, which
// many systems allow everybody for themselves.
func lingers(name string) bool {
	is := func() bool { _, err := os.Stat("/var/lib/systemd/linger/" + name); return err == nil }
	if is() {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	exec.CommandContext(ctx, "loginctl", "--no-ask-password", "enable-linger").Run()
	return is()
}

// launchdText starts hop again only after a failure, so that --stop counts. The
// jobs are not in the group that launchd ends with it. The PATH is that of the
// owner, so that agents with full rights find the same programs after a restart.
func launchdText(s service, args []string, path, log string) string {
	text := func(s string) string {
		var b bytes.Buffer
		xml.EscapeText(&b, []byte(s)) // a buffer never fails
		return "<string>" + b.String() + "</string>"
	}
	var all strings.Builder
	for _, a := range args {
		all.WriteString(text(a))
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key>` + text(s.label) + `
<key>ProgramArguments</key><array>` + all.String() + `</array>
<key>EnvironmentVariables</key><dict><key>PATH</key>` + text(path) + `</dict>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
<key>ThrottleInterval</key><integer>30</integer>
<key>StandardErrorPath</key>` + text(log) + `
</dict></plist>
`
}

// systemdText: KillMode keeps the jobs alive when what started them ends.
func systemdText(s service, args []string, path string) string {
	var all []string
	percent := strings.NewReplacer("%", "%%")
	for _, a := range args {
		all = append(all, strings.NewReplacer("%", "%%", "$", "$$").Replace(strconv.Quote(a)))
	}
	return fmt.Sprintf(`[Unit]
Description=%s

[Service]
Environment=%s
ExecStart=%s
Restart=on-failure
RestartSec=5
KillMode=process

[Install]
WantedBy=default.target
`, s.what, percent.Replace(strconv.Quote("PATH="+path)), strings.Join(all, " "))
}
