//go:build !linux && !darwin

package peercred

import "net"

// PeerPID is unknown here: 0.
func PeerPID(net.Conn) int { return 0 }
