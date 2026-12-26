package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
)

// keeper owns one process and lives on when the connection is lost.
type keeper struct {
	spec Spec
	rec  Record

	mu   sync.Mutex
	cond *sync.Cond // on every change of what follows

	pid int // 0 until it runs

	output *os.File
	size   int64

	input    []byte // not yet given to the process
	received int64
	eof      bool
	deaf     bool // the process takes no input

	client   net.Conn // the one that can give input
	watchers map[net.Conn]bool
	met      bool // a client was here
	idle     *time.Timer

	stopping *End
	end      *End
}

const (
	stopGrace = 3 * time.Second
	// Beyond this the keeper stops reading, whatever the client does.
	maxInput    = 4 * inputWindow
	maxWatchers = 16
)

func runKeeper(id string, in io.Reader) error {
	// Linux ends the command when the thread that started it ends.
	runtime.LockOSThread()
	if err := os.Chdir(sessionPath(id)); err != nil {
		return err
	}
	lockFile, err := os.OpenFile("lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	k := &keeper{watchers: map[net.Conn]bool{}}
	k.cond = sync.NewCond(&k.mu)
	if err := json.NewDecoder(in).Decode(&k.spec); err != nil {
		return err
	}
	if k.rec, err = loadRecord(id); err != nil {
		return err
	}
	if k.output, err = os.OpenFile("output", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600); err != nil {
		return err
	}
	defer k.output.Close()
	l, err := net.Listen("unix", "socket")
	if err != nil {
		return err
	}
	// Not signal.Ignore: the command would ignore them too.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGHUP, syscall.SIGPIPE)
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGTERM, syscall.SIGINT)
	go func() { <-quit; k.stop(endStopped, "the machine is shutting down") }()

	k.leave(nil)
	timeout := time.AfterFunc(k.spec.Timeout, func() {
		k.stop(endTimeout, fmt.Sprintf("it took longer than %s", k.spec.Timeout))
	})
	defer timeout.Stop()
	if err := k.start(); err != nil {
		k.finish(End{Reason: endFailed, Code: -1, Message: err.Error()})
	}
	go func() {
		for {
			c, err := l.Accept()
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err != nil { // such as too many open files, which passes
				time.Sleep(100 * time.Millisecond)
				continue
			}
			go k.serve(c)
		}
	}()

	// A quick command can be over before its client is here.
	time.AfterFunc(startTime, func() { k.change(func() { k.met = true }) })
	k.mu.Lock()
	for k.end == nil || k.client != nil || len(k.watchers) > 0 || !k.met {
		k.cond.Wait()
	}
	k.mu.Unlock()
	l.Close()
	os.RemoveAll(filepath.Join(sessionPath(id), "tmp"))
	if k.spec.Keep == 0 {
		return os.RemoveAll(sessionPath(id))
	}
	return nil
}

func (k *keeper) change(fn func()) {
	k.mu.Lock()
	fn()
	k.cond.Broadcast()
	k.mu.Unlock()
}

func (k *keeper) start() error {
	var err error
	if k.spec.proxy, err = startProxy(&k.spec); err != nil {
		return err
	}
	cmd, err := buildCommand(k.spec)
	if err != nil {
		return err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	dieTogether(cmd.SysProcAttr)
	var theirs []*os.File
	defer func() {
		for _, f := range theirs {
			f.Close()
		}
	}()
	pipe := func() (r, w *os.File, err error) { return os.Pipe() }
	var stdin *os.File
	if k.spec.Input {
		r, w, err := pipe()
		if err != nil {
			return err
		}
		cmd.Stdin, stdin, theirs = r, w, append(theirs, r)
	} else {
		k.deaf = true
	}
	outR, outW, err := pipe()
	if err != nil {
		return err
	}
	errR, errW, err := pipe()
	if err != nil {
		return err
	}
	theirs = append(theirs, outW, errW)
	cmd.Stdout, cmd.Stderr = outW, errW
	if err := adoptOrphans(); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	for _, f := range cmd.ExtraFiles {
		f.Close()
	}
	var stopped *End
	k.change(func() { k.pid, stopped = cmd.Process.Pid, k.stopping })
	if stopped != nil { // while it started
		killAll(cmd.Process.Pid, k.spec.ID)
	}
	go watchFamily(cmd.Process.Pid)
	k.rec.State, k.rec.PID, k.rec.Began = stateRunning, cmd.Process.Pid, beganAt(cmd.Process.Pid)
	if err := saveRecord(k.rec); err != nil {
		killAll(cmd.Process.Pid, k.spec.ID)
		cmd.Wait()
		return err
	}
	var readers sync.WaitGroup
	readers.Add(2)
	go func() { defer readers.Done(); k.collect(outR, 'o') }()
	go func() { defer readers.Done(); k.collect(errR, 'e') }()
	if stdin != nil {
		go k.feed(stdin)
	}
	go func() {
		err := cmd.Wait()
		killAll(cmd.Process.Pid, k.spec.ID) // whatever it left running
		outR.SetReadDeadline(time.Now().Add(2 * time.Second))
		errR.SetReadDeadline(time.Now().Add(2 * time.Second))
		readers.Wait()
		k.finish(endOf(err))
	}()
	return nil
}

func endOf(err error) End {
	var exit *exec.ExitError
	if err == nil {
		return End{Reason: endExit}
	}
	if !errors.As(err, &exit) {
		return End{Reason: endFailed, Code: -1, Message: err.Error()}
	}
	if st, ok := exit.Sys().(syscall.WaitStatus); ok && st.Signaled() {
		return End{Reason: endSignal, Code: 128 + int(st.Signal()), Message: st.Signal().String()}
	}
	return End{Reason: endExit, Code: exit.ExitCode()}
}

func (k *keeper) finish(e End) {
	k.spec.proxy.close()
	k.mu.Lock()
	if k.stopping != nil {
		e = End{Reason: k.stopping.Reason, Code: e.Code, Message: k.stopping.Message}
	}
	k.mu.Unlock()
	now := time.Now().UTC()
	k.rec.State, k.rec.End, k.rec.Ended = stateEnded, &e, &now
	saveRecord(k.rec)
	outcome := fmt.Sprintf("%s %d", e.Reason, e.Code)
	if e.Message != "" {
		outcome += ": " + e.Message
	}
	audit(k.spec.Who, "end", k.spec.ID, outcome)
	k.change(func() { k.end = &e })
}

// stop ends the process, first politely. The first reason counts.
func (k *keeper) stop(reason, message string) {
	k.mu.Lock()
	first := k.stopping == nil && k.end == nil
	if first {
		k.stopping = &End{Reason: reason, Message: message}
	}
	pid := k.pid
	k.mu.Unlock()
	if !first || pid == 0 {
		return // or start sees that it must not go on
	}
	signalCommand(pid, k.spec.Host, syscall.SIGTERM)
	time.AfterFunc(stopGrace, func() {
		k.mu.Lock()
		over := k.end != nil
		k.mu.Unlock()
		if !over {
			killAll(pid, k.spec.ID)
		}
	})
}

// collect saves output before anybody sees it. So a slow client costs disk and
// not memory, and never holds up the process.
func (k *keeper) collect(r *os.File, kind byte) {
	defer r.Close()
	buf := make([]byte, chunkSize)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			k.save(kind, buf[:n])
		}
		if err != nil {
			return
		}
	}
}

func (k *keeper) save(kind byte, data []byte) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.size+int64(len(data)) > k.spec.MaxOutput {
		go k.stop(endOutput, fmt.Sprintf("it wrote more than %d MB", k.spec.MaxOutput>>20))
		return
	}
	pos, err := writeOutput(k.output, k.size, kind, data)
	if err != nil {
		go k.stop(endFailed, "can't save the output: "+err.Error())
		return
	}
	k.size = pos
	k.cond.Broadcast()
}

func (k *keeper) feed(w *os.File) {
	defer w.Close()
	for {
		k.mu.Lock()
		for len(k.input) == 0 && !k.eof && k.end == nil {
			k.cond.Wait()
		}
		n := min(len(k.input), chunkSize)
		piece := k.input[:n]
		k.mu.Unlock()
		if n == 0 {
			return
		}
		_, err := w.Write(piece)
		k.change(func() {
			if k.input = k.input[n:]; len(k.input) == 0 {
				k.input = nil
			}
			if err != nil {
				k.deaf, k.input = true, nil
			}
		})
		if err != nil {
			return
		}
	}
}

// leave notes that a client went away. After the time to keep, nobody comes back.
func (k *keeper) leave(c net.Conn) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.client != c {
		return // another one took over
	}
	k.client = nil
	wait := k.spec.Keep
	if !k.met {
		wait = max(wait, startTime)
	}
	k.idle = time.AfterFunc(wait, func() { k.stop(endStopped, "nobody was connected any more") })
	k.cond.Broadcast()
}

func (k *keeper) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReaderSize(c, 64<<10)
	l := &lines{w: c}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var req Request
	if err := readJSON(r, &req); err != nil {
		return
	}
	switch req.Op {
	case "stop":
		k.stop(endStopped, "")
		k.mu.Lock()
		for k.end == nil {
			k.cond.Wait()
		}
		k.mu.Unlock()
		l.send(Frame{OK: json.RawMessage(`{}`)})
	case "attach":
		k.mu.Lock()
		if req.From < 0 || req.From > k.size {
			k.mu.Unlock()
			l.send(Frame{Error: problem(badRequest, "%d is not a position in the output", req.From)})
			return
		}
		if req.Watch {
			if len(k.watchers) >= maxWatchers {
				k.mu.Unlock()
				l.send(Frame{Error: problem(overLimit, "too many are watching")})
				return
			}
			k.watchers[c] = true
			defer k.change(func() { delete(k.watchers, c) })
		} else {
			if k.client != nil {
				k.client.Close()
			}
			k.client, k.met = c, true
			k.idle.Stop()
			defer k.leave(c)
		}
		took := k.received
		k.cond.Broadcast()
		k.mu.Unlock()
		l.send(Frame{V: protocolVersion, Session: k.spec.ID, Took: &took, Keep: int(k.spec.Keep.Seconds())})
		go k.show(c, l, req.From, took)
		if err := k.listen(c, r, req.Watch); err != nil {
			l.send(Frame{Error: asProblem(err)})
		}
	}
}

// show sends the output, what was taken of the input, and the end.
func (k *keeper) show(c net.Conn, l *lines, pos, took int64) {
	for {
		k.mu.Lock()
		here := func() bool { return k.client == c || k.watchers[c] }
		ack := func() bool { return k.client == c && k.received != took && len(k.input) <= inputWindow }
		for here() && pos >= k.size && !ack() && k.end == nil {
			k.cond.Wait()
		}
		if !here() {
			k.mu.Unlock()
			return
		}
		size, end, acked := k.size, k.end, ack()
		if acked {
			took = k.received
		}
		k.mu.Unlock()
		var err error
		if acked {
			t := took
			err = l.send(Frame{Took: &t})
		}
		if err == nil && pos < size {
			var f Frame
			if f, err = readOutput(k.output, pos, size); err == nil {
				pos, err = f.Pos, l.send(f)
			} else {
				l.send(Frame{Error: asProblem(err)})
			}
		} else if err == nil && end != nil {
			l.send(Frame{End: end, Pos: pos})
			c.(*net.UnixConn).CloseWrite()
			c.SetReadDeadline(time.Now().Add(2 * time.Second))
			return
		}
		if err != nil {
			c.Close()
			return
		}
	}
}

// listen reads what the client sends. It gives nil when the client is gone.
func (k *keeper) listen(c net.Conn, r *bufio.Reader, watch bool) error {
	for {
		k.mu.Lock()
		over := k.end != nil
		k.mu.Unlock()
		if !over {
			c.SetReadDeadline(time.Now().Add(deadAfter))
		}
		line, err := readLine(r)
		if err != nil {
			if errors.Is(err, errLongLine) {
				return problem(badRequest, "%v", err)
			}
			return nil
		}
		if watch {
			continue // it may only look
		}
		var f InputFrame
		if json.Unmarshal(line, &f) != nil {
			return problem(badRequest, "not understood")
		}
		switch f.Signal {
		case "":
		case "interrupt", "terminate":
			k.mu.Lock()
			runs, pid := k.end == nil && k.pid != 0, k.pid
			k.mu.Unlock()
			if runs {
				sig := syscall.SIGINT
				if f.Signal == "terminate" {
					sig = syscall.SIGTERM
				}
				signalCommand(pid, k.spec.Host, sig)
			}
		default:
			return problem(badRequest, "unknown signal %q", f.Signal)
		}
		if f.At == nil {
			continue
		}
		if err := k.take(c, f); err != nil {
			return err
		}
	}
}

// take adds input. What came before, on an earlier connection, is dropped by
// its position.
func (k *keeper) take(c net.Conn, f InputFrame) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if *f.At < 0 || *f.At > k.received {
		return problem(badRequest, "input is missing between %d and %d", k.received, *f.At)
	}
	if known := k.received - *f.At; known < int64(len(f.In)) && !k.eof {
		fresh := f.In[known:]
		k.received += int64(len(fresh))
		if !k.deaf {
			k.input = append(k.input, fresh...)
		}
	}
	if f.EOF {
		k.eof = true
	}
	k.cond.Broadcast()
	for len(k.input) > maxInput && k.client == c && k.end == nil {
		k.cond.Wait()
	}
	return nil
}
