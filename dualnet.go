package main

import (
	"context"
	"errors"
	"net"
	"sync"
	"syscall"
	"time"
)

type countingConn struct {
	net.Conn
	line      *LineInfo
	closeOnce sync.Once
	onClose   func()
}

func (c *countingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.line.RxBytes.Add(int64(n))
	}
	return n, err
}

func (c *countingConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if n > 0 {
		c.line.TxBytes.Add(int64(n))
	}
	return n, err
}

func (c *countingConn) Close() error {
	c.closeOnce.Do(func() {
		c.line.ActiveConns.Add(-1)
		if c.onClose != nil {
			c.onClose()
		}
	})
	return c.Conn.Close()
}

// DualTCPDialer spreads outgoing IPv4 TCP connections across Wi-Fi and Broadband Connection
// and remembers which ISP line owns each remote peer addr for the live Peer Inspector table.
type DualTCPDialer struct {
	lm       *LineManager
	hub      *LogHub
	peerLine sync.Map // remoteAddr -> line alias
}

func NewDualTCPDialer(lm *LineManager, hub *LogHub) *DualTCPDialer {
	return &DualTCPDialer{lm: lm, hub: hub}
}

func (d *DualTCPDialer) LineForPeer(addr string) string {
	if v, ok := d.peerLine.Load(addr); ok {
		return v.(string)
	}
	return "Inbound"
}

func (d *DualTCPDialer) DialerNetwork() string {
	return "tcp4"
}

func (d *DualTCPDialer) Dial(ctx context.Context, addr string) (net.Conn, error) {
	return d.DialContext(ctx, "tcp4", addr)
}

func (d *DualTCPDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err == nil {
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			var plain net.Dialer
			return plain.DialContext(ctx, "tcp4", addr)
		}
		if host == "localhost" {
			var plain net.Dialer
			return plain.DialContext(ctx, "tcp4", addr)
		}
	}

	line := d.lm.PickNext()
	if line == nil {
		var plain net.Dialer
		plain.Timeout = 10 * time.Second
		return plain.DialContext(ctx, "tcp4", addr)
	}

	conn, ms, err := d.dialViaLine(ctx, line, addr)
	if err != nil {
		line.DialErrors.Add(1)
		if d.hub != nil {
			d.hub.Logf("DEBUG", "DIAL", "%s -> %s FAIL (%dms): %v", shortLine(line.Alias), addr, ms, err)
		}
		// Only retry on the other line for local route/socket errors (e.g. WSAENETUNREACH / 10051).
		// Retrying dead/firewalled remote timeouts wastes half-open slots and slows peer discovery.
		if ctx.Err() == nil && isLocalRouteError(err) {
			if alt := d.lm.OtherLine(line.Alias); alt != nil {
				conn2, ms2, err2 := d.dialViaLine(ctx, alt, addr)
				if err2 == nil {
					alt.FallbackOk.Add(1)
					if d.hub != nil {
						d.hub.Logf("INFO", "DIAL", "fallback %s -> %s OK (%dms)", shortLine(alt.Alias), addr, ms2)
					}
					return conn2, nil
				}
				alt.DialErrors.Add(1)
			}
		}
		return nil, err
	}
	if d.hub != nil {
		d.hub.Logf("DEBUG", "DIAL", "%s (%s) -> %s OK (%dms)", shortLine(line.Alias), line.IP, addr, ms)
	}
	return conn, nil
}

func isLocalRouteError(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case 10051, // WSAENETUNREACH
			10049, // WSAEADDRNOTAVAIL
			10050, // WSAENETDOWN
			10065: // WSAEHOSTUNREACH
			return true
		}
	}
	return false
}

func shortLine(alias string) string {
	if alias == "Broadband Connection" {
		return "PPPoE"
	}
	return alias
}

func (d *DualTCPDialer) dialViaLine(ctx context.Context, line *LineInfo, addr string) (net.Conn, int64, error) {
	ip := net.ParseIP(line.IP)
	dialer := &net.Dialer{
		LocalAddr: &net.TCPAddr{IP: ip, Port: 0},
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	line.Dials.Add(1)
	t0 := time.Now()
	raw, err := dialer.DialContext(ctx, "tcp4", addr)
	ms := time.Since(t0).Milliseconds()
	if err != nil {
		return nil, ms, err
	}
	line.DialOk.Add(1)
	line.LatencySum.Add(ms)
	line.LatencyCnt.Add(1)
	line.ActiveConns.Add(1)
	remote := raw.RemoteAddr().String()
	d.peerLine.Store(remote, line.Alias)
	d.peerLine.Store(addr, line.Alias)
	return &countingConn{
		Conn: raw,
		line: line,
		onClose: func() {
			d.peerLine.Delete(remote)
		},
	}, ms, nil
}
