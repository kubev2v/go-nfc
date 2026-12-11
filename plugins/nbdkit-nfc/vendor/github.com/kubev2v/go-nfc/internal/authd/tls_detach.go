package authd

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"net"
	"reflect"
	"unsafe"

	"golang.org/x/sys/unix"
)

// detachTLS dup's the TCP socket and returns a raw connection for vpxa-nfc proxy mode.
// After PROXY vpxa-nfc, the NFC service speaks plaintext on the socket.
func detachTLS(old *tls.Conn) (net.Conn, error) {
	tcpConn, ok := old.NetConn().(*net.TCPConn)
	if !ok {
		return nil, fmt.Errorf("expected TCP connection behind TLS")
	}

	f, err := tcpConn.File()
	if err != nil {
		return nil, fmt.Errorf("dup socket: %w", err)
	}

	raw, err := net.FileConn(f)
	f.Close()
	if err != nil {
		return nil, fmt.Errorf("file conn: %w", err)
	}

	if tc, ok := raw.(*net.TCPConn); ok {
		setKeepalive(tc, 60, 6, 8)
	}
	return raw, nil
}

// prefixConn prepends buffered bytes before reading from the underlying conn.
type prefixConn struct {
	net.Conn
	prefix []byte
}

func (c *prefixConn) Read(p []byte) (int, error) {
	if len(c.prefix) > 0 {
		n := copy(p, c.prefix)
		c.prefix = c.prefix[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}

// rewrapTLS detaches from the authd TLS session and starts a fresh TLS session
// to the NFC service, mirroring connectnfc.py's os.dup/detach/wrap_socket flow.
func rewrapTLS(old *tls.Conn, host, thumbprint string, insecure bool) (*tls.Conn, error) {
	prefix := tlsUnread(old)

	raw, err := detachTLS(old)
	if err != nil {
		return nil, err
	}

	conn := &prefixConn{Conn: raw, prefix: prefix}
	nfcTLS := tls.Client(conn, tlsConfig(host, thumbprint, insecure))
	if err := nfcTLS.Handshake(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("nfc tls handshake: %w", err)
	}
	discardUnderlying(old)
	return nfcTLS, nil
}

// discardUnderlying closes the authd-side fd without sending TLS close_notify on the
// shared socket (the dup'd fd used for NFC must stay up).
func discardUnderlying(c *tls.Conn) {
	tcp, ok := c.NetConn().(*net.TCPConn)
	if !ok {
		return
	}
	raw, err := tcp.SyscallConn()
	if err != nil {
		return
	}
	_ = raw.Control(func(fd uintptr) {
		_ = unix.Close(int(fd))
	})
}

func tlsUnread(c *tls.Conn) []byte {
	v := reflect.ValueOf(c).Elem()
	f := v.FieldByName("rawInput")
	if !f.IsValid() {
		return nil
	}
	f = reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem()
	b, ok := f.Interface().(bytes.Buffer)
	if !ok || b.Len() == 0 {
		return nil
	}
	return append([]byte(nil), b.Bytes()...)
}
