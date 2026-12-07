//go:build !linux

package repository

import "syscall"

// upstreamDialControl is nil off Linux: TCP_USER_TIMEOUT is a Linux socket
// option, and KeepAliveConfig alone bounds idle connections on other OSes.
var upstreamDialControl func(network, address string, c syscall.RawConn) error
