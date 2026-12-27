package proto

// Port is a TCP port on which a program of a machine listens.
type Port struct {
	Port    int    `json:"port"`
	Address string `json:"address"`
	Program string `json:"program,omitempty"` // empty when it is of another user
	PID     int    `json:"pid,omitempty"`
}
