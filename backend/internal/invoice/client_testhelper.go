//go:build unit || integration

package invoice

import "github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"

// NewClientForTest constructs a client that allows loopback test servers (unit/integration tests only).
func NewClientForTest() *Client {
	return newClientWithPolicy(urlvalidator.OutboundPolicy{
		AllowPrivate:      true,
		AllowInsecureHTTP: true,
	})
}
