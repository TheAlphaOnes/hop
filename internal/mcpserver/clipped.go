package mcpserver

import (
	"fmt"
	"strings"
	"sync"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// clipped keeps the start and the end of long output.
type clipped struct {
	mu         sync.Mutex
	head, tail []byte
	dropped    int
}

func (c *clipped) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(p)
	if room := maxOutput/2 - len(c.head); room > 0 {
		k := min(room, len(p))
		c.head = append(c.head, p[:k]...)
		p = p[k:]
	}
	c.tail = append(c.tail, p...)
	if extra := len(c.tail) - maxOutput/2; extra > 0 {
		c.dropped += extra
		c.tail = append([]byte(nil), c.tail[extra:]...)
	}
	return n, nil
}

func (c *clipped) show(f proto.Frame) error {
	c.Write(f.Out)
	c.Write(f.Err)
	return nil
}

func (c *clipped) String() string {
	mid := ""
	if c.dropped > 0 {
		mid = fmt.Sprintf("\n[... %d bytes left out ...]\n", c.dropped)
	}
	return strings.ToValidUTF8(string(c.head)+mid+string(c.tail), "\uFFFD")
}
