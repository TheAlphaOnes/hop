package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"syscall"
	"time"
)

// Spec is what the gate tells a keeper through a pipe. It is never on disk,
// because the environment can hold secrets.
type Spec struct {
	ID        string
	Peer      string
	Who       string // for the log
	Command   []string
	Folder    string
	Dir       string
	Env       map[string]string
	Host      bool
	Input     bool
	Network   bool
	Read      []string
	Keep      time.Duration
	Timeout   time.Duration
	MaxOutput int64
	Hosts     []string // what it can reach without Network
	Logins    []string

	proxy *proxy // only in the keeper
}

// Record is what stays of a session on disk.
type Record struct {
	ID      string     `json:"id"`
	Peer    string     `json:"peer"`
	Command []string   `json:"command"`
	Dir     string     `json:"dir"`
	Host    bool       `json:"host,omitempty"`
	State   string     `json:"state"` // starting, running, ended, lost
	End     *End       `json:"end,omitempty"`
	Started time.Time  `json:"started"`
	Ended   *time.Time `json:"ended,omitempty"`
	PID     int        `json:"pid,omitempty"`
	Began   int64      `json:"began,omitempty"` // of the process, to know it again
	Agent   string     `json:"agent,omitempty"`
	Task    string     `json:"task,omitempty"`
	Branch  string     `json:"branch,omitempty"`
	Thread  string     `json:"thread,omitempty"` // first job of the same talk
}

const (
	stateStarting = "starting"
	stateRunning  = "running"
	stateEnded    = "ended"
	stateLost     = "lost"
)

const (
	startTime    = 10 * time.Second
	keepEnded    = 7 * 24 * time.Hour
	maxEndedEach = 50
)

var sessionRe = regexp.MustCompile(`^[0-9a-f]{16,64}$`)

func sessionsPath() string            { return filepath.Join(hopHome, "sessions") }
func sessionPath(id string) string    { return filepath.Join(sessionsPath(), id) }
func outputPath(id string) string     { return filepath.Join(sessionPath(id), "output") }
func recordPath(id string) string     { return filepath.Join(sessionPath(id), "session.json") }
func keeperLockPath(id string) string { return filepath.Join(sessionPath(id), "lock") }

func saveRecord(r Record) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return writeAtomic(recordPath(r.ID), b, 0o600)
}

// loadRecord also finds out whether the keeper is still there.
func loadRecord(id string) (Record, error) {
	var r Record
	if !sessionRe.MatchString(id) {
		return r, problem(notFound, "there is no session %q", id)
	}
	alive := keeperLives(id) // before reading, so an end in between is seen
	b, err := os.ReadFile(recordPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return r, problem(notFound, "there is no session %q", id)
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, err
	}
	fresh := r.State == stateStarting && time.Since(r.Started) < startTime
	if !alive && !fresh && (r.State == stateRunning || r.State == stateStarting) {
		r.State = stateLost
		r.End = &End{Reason: endLost, Code: -1, Message: "the machine restarted, or hop was killed there"}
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

// allRecords gives the newest first. An empty peer means all of them.
func allRecords(peer string) ([]Record, error) {
	entries, err := os.ReadDir(sessionsPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	all := []Record{}
	for _, e := range entries {
		if r, err := loadRecord(e.Name()); err == nil && (peer == "" || r.Peer == peer) {
			all = append(all, r)
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Started.After(all[j].Started) })
	return all, nil
}

func (r Record) lives() bool { return r.State == stateRunning || r.State == stateStarting }

// makeSession reserves the folder of a new session. It says false when the
// session is there already. The caller holds the state lock.
func makeSession(r Record, limit int) (bool, error) {
	if old, err := loadRecord(r.ID); err == nil {
		if old.Peer != r.Peer {
			return false, problem(notFound, "there is no session %q", r.ID)
		}
		return false, nil
	}
	mine, err := allRecords(r.Peer)
	if err != nil {
		return false, err
	}
	living, ended := 0, 0
	for _, old := range mine {
		if old.lives() {
			living++
			continue
		}
		if old.State == stateLost { // its keeper could not clean up
			cleanLost(old.PID, old.ID, old.Began)
			old.State = stateEnded
			saveRecord(old)
		}
		if ended++; ended > maxEndedEach || time.Since(old.Started) > keepEnded && (old.Ended == nil || time.Since(*old.Ended) > keepEnded) {
			os.RemoveAll(sessionPath(old.ID))
		}
	}
	if living >= limit {
		return false, problem(overLimit, "%d sessions run already, and that is the limit of this machine", living)
	}
	if err := os.MkdirAll(sessionPath(r.ID), 0o700); err != nil {
		return false, err
	}
	return true, saveRecord(r)
}

func startKeeper(spec Spec) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	b, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "--home", hopHome, "keeper", spec.ID)
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	if _, err := in.Write(b); err != nil {
		return err
	}
	return in.Close()
}

// dialKeeper goes into the folder first: the path of a socket may have only
// about 100 characters.
func dialKeeper(id string) (*net.UnixConn, error) {
	if err := os.Chdir(sessionPath(id)); err != nil {
		return nil, err
	}
	return net.DialUnix("unix", nil, &net.UnixAddr{Name: "socket", Net: "unix"})
}

// attach connects a client with a session, or replays one that has ended.
func attach(id string, from int64, watch bool, in *bufio.Reader, out io.Writer) error {
	deadline := time.Now().Add(startTime)
	for {
		if conn, err := dialKeeper(id); err == nil {
			defer conn.Close()
			if err := (&lines{w: conn}).send(Request{V: protocolVersion, Op: "attach", From: from, Watch: watch}); err != nil {
				return err
			}
			done := make(chan struct{}, 2)
			go func() { io.Copy(conn, in); done <- struct{}{} }()
			go func() { io.Copy(out, conn); done <- struct{}{} }()
			<-done
			return nil
		}
		r, err := loadRecord(id)
		if err != nil {
			return err
		}
		if !r.lives() {
			return replay(r, from, out)
		}
		if time.Now().After(deadline) {
			return problem(internalError, "the session does not answer")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func replay(r Record, from int64, out io.Writer) error {
	l := &lines{w: out}
	var took int64
	if err := l.send(Frame{V: protocolVersion, Session: r.ID, Took: &took}); err != nil {
		return err
	}
	pos, err := sendOutput(r.ID, from, 0, l.send)
	if err != nil {
		return err
	}
	return l.send(Frame{End: r.End, Pos: pos})
}

// sendOutput sends the saved output from a position on, and at most about max
// bytes if max is not 0. It gives the position behind the last piece.
func sendOutput(id string, from, max int64, send func(any) error) (int64, error) {
	f, err := os.Open(outputPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil // it never started
	}
	if err != nil {
		return from, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return from, err
	}
	for pos := from; ; {
		if pos >= st.Size() || max > 0 && pos-from >= max {
			return pos, nil
		}
		fr, err := readOutput(f, pos, st.Size())
		if errors.Is(err, errPartial) {
			return pos, nil // the keeper is writing it right now
		}
		if err != nil {
			return pos, err
		}
		if err := send(fr); err != nil {
			return pos, err
		}
		pos = fr.Pos
	}
}

// Output is saved in pieces: one byte for the kind, four for the length, and
// the data. A position is the place of a piece in the file.
const pieceHead = 5

func writeOutput(f io.WriterAt, pos int64, kind byte, data []byte) (int64, error) {
	b := make([]byte, pieceHead, pieceHead+len(data))
	b[0] = kind
	binary.BigEndian.PutUint32(b[1:], uint32(len(data)))
	n, err := f.WriteAt(append(b, data...), pos)
	return pos + int64(n), err
}

var errPartial = errors.New("only half of this piece is there")

func readOutput(f io.ReaderAt, pos, size int64) (Frame, error) {
	var h [pieceHead]byte
	bad := problem(badRequest, "%d is not a position in the output", pos)
	if pos < 0 || pos > size {
		return Frame{}, bad
	}
	if pos+pieceHead > size {
		return Frame{}, errPartial
	}
	if _, err := f.ReadAt(h[:], pos); err != nil {
		return Frame{}, err
	}
	n := int64(binary.BigEndian.Uint32(h[1:]))
	if n > chunkSize || h[0] != 'o' && h[0] != 'e' {
		return Frame{}, bad
	}
	if pos+pieceHead+n > size {
		return Frame{}, errPartial
	}
	data := make([]byte, n)
	if _, err := f.ReadAt(data, pos+pieceHead); err != nil {
		return Frame{}, err
	}
	fr := Frame{Pos: pos + pieceHead + n}
	if h[0] == 'o' {
		fr.Out = data
	} else {
		fr.Err = data
	}
	return fr, nil
}

// stopSession ends a session and waits until it is over.
func stopSession(id string) error {
	r, err := loadRecord(id)
	if err != nil || !r.lives() {
		return err
	}
	conn, err := dialKeeper(id)
	// One that starts just now has no socket yet, and must not get away.
	for deadline := time.Now().Add(startTime); err != nil; conn, err = dialKeeper(id) {
		if r, gone := loadRecord(id); gone != nil || !r.lives() {
			return nil // it ended in between
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(20 * time.Second))
	if err := (&lines{w: conn}).send(Request{V: protocolVersion, Op: "stop"}); err != nil {
		return err
	}
	var fr Frame
	if err := readJSON(bufio.NewReader(conn), &fr); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}
