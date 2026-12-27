package client

import (
	"bufio"
	"net"
	"testing"
	"time"

	"github.com/TheAlphaOnes/hop/internal/direct"
)

// The network can die while input is on its way. The write then hangs, and
// leaving that connection must not hang with it, or hop never connects again.
func TestCloseWhileAWriteHangs(t *testing.T) {
	ours, theirs := net.Pipe() // nobody reads theirs
	defer theirs.Close()
	w := direct.NewConn(ours)
	l := &link{wire: w, in: wireInput{w}, out: bufio.NewReader(w), done: func() {}}
	wrote := make(chan struct{})
	go func() {
		l.in.Write([]byte("x"))
		close(wrote)
	}()
	time.Sleep(100 * time.Millisecond)
	closed := make(chan struct{})
	go func() {
		l.close()
		close(closed)
	}()
	for _, c := range []chan struct{}{closed, wrote} {
		select {
		case <-c:
		case <-time.After(5 * time.Second):
			t.Fatal("it hangs")
		}
	}
}
