package procs

import (
	"encoding/binary"
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// Listening gives the TCP ports on which programs wait. The program of a port is
// known only when its open files can be read, so for one of this user.
func Listening() ([]proto.Port, error) {
	var all []listener
	for _, name := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, err := os.ReadFile(name)
		if errors.Is(err, os.ErrNotExist) {
			continue // a system without IPv6
		}
		if err != nil {
			// Android lets no app see this.
			return nil, proto.NewProblem(proto.Unavailable, "this machine does not let hop see which ports listen: %v", err)
		}
		all = append(all, parseProcNet(string(b), binary.NativeEndian)...)
	}
	owners := socketOwners()
	ports := make([]proto.Port, len(all))
	for i, l := range all {
		ports[i] = l.port
		if pid := owners[l.inode]; pid != 0 {
			name, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
			ports[i].PID, ports[i].Program = pid, strings.TrimSuffix(string(name), "\n")
		}
	}
	return onePerPort(ports), nil
}

// socketOwners says which process has each socket, by its inode.
func socketOwners() map[string]int {
	owners := map[string]int{}
	for _, p := range allProcs() {
		dir := "/proc/" + strconv.Itoa(p.pid) + "/fd/"
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, f := range files {
			to, _ := os.Readlink(dir + f.Name())
			if inode, ok := strings.CutPrefix(to, "socket:["); ok {
				inode = strings.TrimSuffix(inode, "]")
				// Children share the socket of a server: the first one opened it.
				if _, known := owners[inode]; !known {
					owners[inode] = p.pid
				}
			}
		}
	}
	return owners
}
