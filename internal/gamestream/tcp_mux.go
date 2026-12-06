package gamestream

import (
	"bufio"
	"bytes"
	"net"
	"sync"
	"time"
)

// tcpMux owns one public listener; each protocol retains its existing server.
type tcpMux struct {
	net.Listener
	done    chan struct{}
	mu      sync.Mutex
	closed  bool
	pending map[net.Conn]bool
	routes  [3]*protocolListener
}

type protocolListener struct {
	mux   *tcpMux
	conns chan net.Conn
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func newTCPMux(l net.Listener) *tcpMux {
	m := &tcpMux{Listener: l, done: make(chan struct{}), pending: make(map[net.Conn]bool)}
	for i := range m.routes {
		m.routes[i] = &protocolListener{mux: m, conns: make(chan net.Conn)}
	}
	return m
}

func (m *tcpMux) serve() {
	defer m.Close()
	for {
		c, err := m.Listener.Accept()
		if err != nil {
			return
		}
		m.mu.Lock()
		if m.closed || len(m.pending) >= 16 {
			m.mu.Unlock()
			c.Close()
			continue
		}
		m.pending[c] = true
		m.mu.Unlock()
		go m.dispatch(c)
	}
}

func (m *tcpMux) dispatch(c net.Conn) {
	delivered := false
	defer func() {
		m.mu.Lock()
		delete(m.pending, c)
		m.mu.Unlock()
		if !delivered {
			c.Close()
		}
	}()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReaderSize(c, 4096)
	first, err := r.Peek(1)
	if err != nil {
		return
	}
	route := 2 // Plain RTSP or its authenticated encrypted envelope.
	if first[0] == 0x16 {
		route = 1 // TLS ClientHello.
	} else if first[0]&0x80 == 0 {
		// Peek preserves the complete request for the selected parser. Bound
		// classification independently of HTTP and RTSP's own header limits.
		for n := 1; n <= 4096; n++ {
			line, err := r.Peek(n)
			if err != nil {
				return
			}
			if line[n-1] != '\n' {
				if n == 4096 {
					return
				}
				continue
			}
			if bytes.HasSuffix(line, []byte(" HTTP/1.1\r\n")) || bytes.HasSuffix(line, []byte(" HTTP/1.0\r\n")) {
				route = 0
			} else if !bytes.HasSuffix(line, []byte(" RTSP/1.0\r\n")) {
				return
			}
			break
		}
	}
	c.SetReadDeadline(time.Time{})
	select {
	case m.routes[route].conns <- &bufferedConn{Conn: c, reader: r}:
		delivered = true
	case <-m.done:
	}
}

func (m *tcpMux) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	close(m.done)
	err := m.Listener.Close()
	for c := range m.pending {
		c.Close()
	}
	return err
}

func (l *protocolListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.mux.done:
		return nil, net.ErrClosed
	}
}
func (l *protocolListener) Close() error   { return l.mux.Close() }
func (l *protocolListener) Addr() net.Addr { return l.mux.Addr() }
