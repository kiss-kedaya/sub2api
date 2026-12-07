package repository

import "time"

// TCP keep-alive of upstream connections (newUpstreamDialer). A connection
// whose peer stops answering is aborted upstreamTCPUserTimeout after its last
// received packet: idle 15s, then 3 probes 5s apart (30s total vs Go default 165s).
//
// TCP_USER_TIMEOUT (Linux only, see upstreamDialControl) is set to
// idle + interval * count so the kernel aborts unacknowledged writes and
// keep-alive probes within the same 30s bound.
const (
	upstreamKeepAliveIdle     = 15 * time.Second
	upstreamKeepAliveInterval = 5 * time.Second
	upstreamKeepAliveCount    = 3
	upstreamTCPUserTimeout    = upstreamKeepAliveIdle + upstreamKeepAliveInterval*upstreamKeepAliveCount
)
