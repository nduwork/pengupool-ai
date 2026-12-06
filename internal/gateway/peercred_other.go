//go:build !linux && !darwin

package gateway

import (
	"net"

	"github.com/nduwork/pengupool-ai/internal/peercred"
)

// checkPeerUID has no platform support here, so the peer check is best-effort: the socket's
// directory permissions are what keep other users out.
func checkPeerUID(net.Conn) error { return nil }

// peerPID is the unix-socket peer's process id, or 0 when it cannot be read.
func peerPID(c net.Conn) int { return peercred.PeerPID(c) }
