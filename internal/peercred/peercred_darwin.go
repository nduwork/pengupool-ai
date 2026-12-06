//go:build darwin

package peercred

import (
	"net"

	"golang.org/x/sys/unix"
)

// PeerPID is the unix-socket peer's process id (LOCAL_PEERPID), or 0 when it cannot be read.
func PeerPID(c net.Conn) int {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0
	}
	pid := 0
	if err := raw.Control(func(fd uintptr) {
		pid, _ = unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	}); err != nil {
		return 0
	}
	return pid
}
