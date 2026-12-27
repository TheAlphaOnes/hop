//go:build linux || darwin

// Package session keeps a command running without a connection, one keeper for
// each, with its output on disk.
package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"github.com/TheAlphaOnes/hop/internal/procs"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

const (
	startTime = 10 * time.Second

	// What is over stays this long. Only big outputs go earlier.
	keepEnded    = 30 * 24 * time.Hour
	maxEndedEach = 500
	maxKeptBytes = 1 << 30
	keepBig      = 24 * time.Hour
)

func outputPath(id string) string { return filepath.Join(store.SessionPath(id), "output") }

func recordPath(id string) string { return filepath.Join(store.SessionPath(id), "session.json") }

func keeperLockPath(id string) string { return filepath.Join(store.SessionPath(id), "lock") }

func saveRecord(r proto.Record) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return store.WriteAtomic(recordPath(r.ID), b, 0o600)
}

// Load also finds out whether the keeper is still there.
func Load(id string) (proto.Record, error) {
	var r proto.Record
	if !proto.SessionRe.MatchString(id) {
		return r, proto.NewProblem(proto.NotFound, "there is no session %q", id)
	}
	alive := keeperLives(id) // before reading, so an end in between is seen
	b, err := os.ReadFile(recordPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return r, proto.NewProblem(proto.NotFound, "there is no session %q", id)
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, err
	}
	fresh := r.State == proto.StateStarting && time.Since(r.Started) < startTime
	if !alive && !fresh && (r.State == proto.StateRunning || r.State == proto.StateStarting) {
		r.State = proto.StateLost
		r.End = &proto.End{Reason: proto.EndLost, Code: -1, Message: "the machine restarted, or hop was killed there"}
	}
	return r, nil
}

// keeperLives asks the kernel. A process id could belong to another program by now.
func keeperLives(id string) bool {
	f, err := os.OpenFile(keeperLockPath(id), os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

// All gives the newest first. An empty peer means all of them.
func All(peer string) ([]proto.Record, error) {
	entries, err := os.ReadDir(store.SessionsPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	all := []proto.Record{}
	for _, e := range entries {
		if r, err := Load(e.Name()); err == nil && (peer == "" || r.Peer == peer) {
			all = append(all, r)
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Started.After(all[j].Started) })
	return all, nil
}

// Make reserves the folder of a new session. It says false when the
// session is there already. A limit of 0 is none. The caller holds the state lock.
func Make(r proto.Record, limit int) (bool, error) {
	if old, err := Load(r.ID); err == nil {
		if old.Peer != r.Peer {
			return false, proto.NewProblem(proto.NotFound, "there is no session %q", r.ID)
		}
		return false, nil
	}
	mine, err := All(r.Peer)
	if err != nil {
		return false, err
	}
	living, ended, kept := 0, 0, int64(0)
	for _, old := range mine {
		if old.Lives() {
			living++
			continue
		}
		if old.State == proto.StateLost { // its keeper could not clean up
			procs.CleanLost(old.PID, old.ID, old.Began)
			old.State = proto.StateEnded
			saveRecord(old)
		}
		over := old.Started
		if old.Ended != nil {
			over = *old.Ended
		}
		if f, err := os.Stat(outputPath(old.ID)); err == nil {
			kept += f.Size()
		}
		ended++
		if age := time.Since(over); ended > maxEndedEach || age > keepEnded || kept > maxKeptBytes && age > keepBig {
			os.RemoveAll(store.SessionPath(old.ID))
		}
	}
	if limit > 0 && living >= limit {
		return false, proto.NewProblem(proto.OverLimit, "%d sessions run already, and that is the limit of this machine", living)
	}
	if err := os.MkdirAll(store.SessionPath(r.ID), 0o700); err != nil {
		return false, err
	}
	return true, saveRecord(r)
}

// dialKeeper goes into the folder first: the path of a socket may have only
// about 100 characters.
func dialKeeper(id string) (*net.UnixConn, error) {
	if err := os.Chdir(store.SessionPath(id)); err != nil {
		return nil, err
	}
	return net.DialUnix("unix", nil, &net.UnixAddr{Name: "socket", Net: "unix"})
}

// Attach connects a client with a session, or replays one that has ended.
func Attach(id string, from int64, watch bool, in *bufio.Reader, out io.Writer) error {
	deadline := time.Now().Add(startTime)
	for {
		if conn, err := dialKeeper(id); err == nil {
			defer conn.Close()
			if err := (&proto.Lines{W: conn}).Send(proto.Request{V: proto.Version, Op: "attach", From: from, Watch: watch}); err != nil {
				return err
			}
			done := make(chan struct{}, 2)
			go func() { io.Copy(conn, in); done <- struct{}{} }()
			go func() { io.Copy(out, conn); done <- struct{}{} }()
			<-done
			return nil
		}
		r, err := Load(id)
		if err != nil {
			return err
		}
		if !r.Lives() {
			return replay(r, from, out)
		}
		if time.Now().After(deadline) {
			return proto.NewProblem(proto.InternalError, "the session does not answer")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func replay(r proto.Record, from int64, out io.Writer) error {
	l := &proto.Lines{W: out}
	var took int64
	if err := l.Send(proto.Frame{V: proto.Version, Session: r.ID, Took: &took, Terminal: r.Terminal}); err != nil {
		return err
	}
	pos, err := SendOutput(r.ID, from, 0, l.Send)
	if err != nil {
		return err
	}
	return l.Send(proto.Frame{End: r.End, Pos: pos})
}

// Stop ends a session and waits until it is over.
func Stop(id string) error {
	r, err := Load(id)
	if err != nil || !r.Lives() {
		return err
	}
	conn, err := dialKeeper(id)
	// One that starts just now has no socket yet, and must not get away.
	for deadline := time.Now().Add(startTime); err != nil; conn, err = dialKeeper(id) {
		if r, gone := Load(id); gone != nil || !r.Lives() {
			return nil // it ended in between
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(20 * time.Second))
	if err := (&proto.Lines{W: conn}).Send(proto.Request{V: proto.Version, Op: "stop"}); err != nil {
		return err
	}
	var fr proto.Frame
	if err := proto.ReadJSON(bufio.NewReader(conn), &fr); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}
