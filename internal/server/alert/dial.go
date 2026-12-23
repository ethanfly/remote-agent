package alert

import (
	"context"
	"net"
	"time"
)

type netDialerShim struct{}

func (netDialerShim) dial(ctx context.Context, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 10 * time.Second}
	return d.DialContext(ctx, "tcp", addr)
}

func splitHostPort(addr string) (string, string, error) {
	return net.SplitHostPort(addr)
}
