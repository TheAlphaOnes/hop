//go:build linux || darwin

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"golang.org/x/sys/unix"

	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// Ready says why this machine has no sandbox.
func Ready() error {
	switch runtime.GOOS {
	case "linux":
		err := bubblewrapReady()
		if err == nil || builtinReady() == nil {
			return nil
		}
		return err // bubblewrap is the better one to repair
	case "darwin":
		if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
			return errors.New("this Mac has no sandbox-exec")
		}
		return nil
	}
	return errors.New("there is no sandbox for " + runtime.GOOS + " yet")
}

// Builtin is the Kind of a Linux without bubblewrap.
const Builtin = "built-in"

// Kind names the sandbox that this machine uses, if it has one.
func Kind() string {
	switch {
	case runtime.GOOS != "linux":
		return "Seatbelt"
	case bubblewrapReady() == nil:
		return "bubblewrap"
	}
	return Builtin
}

// bubblewrapReady says why bubblewrap can't be used.
var bubblewrapReady = sync.OnceValue(func() error {
	path, err := exec.LookPath("bwrap")
	if err != nil {
		return errors.New("the sandbox needs bubblewrap; install it with your package manager, such as: sudo apt install bubblewrap")
	}
	if st, err := os.Stat(path); err != nil || st.Mode()&os.ModeSetuid != 0 {
		return fmt.Errorf("%s runs as root (setuid), which had security holes; install the normal bubblewrap", path)
	}
	out, err := exec.Command("bwrap", "--unshare-all", "--ro-bind", "/", "/", "true").CombinedOutput()
	if err == nil {
		return nil
	}
	if ubuntuBlocks() {
		return errors.New(`Ubuntu blocks bubblewrap until it has an AppArmor profile. Run:
  sudo apt install apparmor-profiles
  sudo cp /usr/share/apparmor/extra-profiles/bwrap-userns-restrict /etc/apparmor.d/
  sudo apparmor_parser -r /etc/apparmor.d/bwrap-userns-restrict`)
	}
	return fmt.Errorf("bubblewrap doesn't work on this machine: %s", strings.TrimSpace(string(out)))
})

func ubuntuBlocks() bool {
	b, _ := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
	return strings.TrimSpace(string(b)) == "1"
}

// Prove tries to break out. Apple doesn't promise that sandbox-exec goes
// on working, and a sandbox that silently does nothing is worse than none. The
// answer is kept until the system or hop changes.
func Prove() error {
	if err := Ready(); err != nil {
		return err
	}
	var u unix.Utsname
	if err := unix.Uname(&u); err != nil {
		return err
	}
	key := proto.Hop + " " + Kind() + " " + unix.ByteSliceToString(u.Release[:]) + " " + unix.ByteSliceToString(u.Version[:])
	proof := filepath.Join(store.Home, "sandbox-proof")
	if b, err := os.ReadFile(proof); err == nil && string(b) == key {
		return nil
	}
	dir, err := os.MkdirTemp(store.Home, "proof-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	in, secret, planted := filepath.Join(dir, "in"), filepath.Join(dir, "secret"), filepath.Join(dir, "planted")
	if err := errors.Join(os.Mkdir(in, 0o700), os.WriteFile(secret, []byte("SECRET"), 0o600)); err != nil {
		return err
	}
	id := proto.LongID()
	defer os.RemoveAll(store.SessionPath(id))
	cmd, err := Build(Spec{ID: id, Folder: in, Dir: in, Command: []string{"/bin/sh", "-c",
		`echo works > "$1"; cat "$1"; cat "$2"; ls "$4"; echo x > "$3"`, "sh", filepath.Join(in, "file"), secret, planted, dir}})
	if err != nil {
		return err
	}
	out, _ := cmd.CombinedOutput()
	if !strings.Contains(string(out), "works") {
		return fmt.Errorf("the sandbox doesn't work on this machine: %s", proto.Printable(strings.TrimSpace(string(out))))
	}
	if _, err := os.Stat(planted); err == nil || strings.Contains(string(out), "SECRET") {
		return errors.New("the sandbox does not hold on this machine, so hop won't use it")
	}
	return store.WriteAtomic(proof, []byte(key), 0o600)
}
