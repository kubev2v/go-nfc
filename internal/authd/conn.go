package authd

import (
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/kubev2v/go-nfc/internal/tlspin"
	"golang.org/x/sys/unix"
)

const frameSize = 264

// Conn holds a connection to the NFC block service after authd negotiation.
type Conn struct {
	net.Conn
	host string
}

// DialOptions configures authd + NFC setup.
type DialOptions struct {
	Host       string
	Port       int
	Session    string
	Service    string // e.g. nfc, vpxa-nfc from NfcGetVmFiles
	Thumbprint string // ESXi SSL thumbprint from NfcGetVmFiles
	User       string // ESXi/vCenter user for legacy authd (530) login
	Password   string
	Insecure   bool
}

// Dial connects to authd, performs text and binary handshakes, returns NFC block-ready conn.
func dialAddr(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func Dial(opts DialOptions) (*Conn, error) {
	addr := dialAddr(opts.Host, opts.Port)
	raw, err := dialTCP(addr)
	if err != nil {
		return nil, fmt.Errorf("tcp dial %s: %w", addr, err)
	}

	setKeepalive(raw, 10, 1, 1)

	// Read plaintext banner.
	buf := make([]byte, 1024)
	_, _ = raw.Read(buf)

	// Authd expects the client to pin the host certificate during TLS. ESXi 7
	// often advertises NFCSSL but not SHA256 in the banner; use THUMBPRINT (SHA1)
	// in that case (VDDK does the same), not THUMBPRINT_SHA2.
	tlsCfg := tlsConfig(opts.Host, opts.Thumbprint, authdTLSInsecure(opts))
	tlsConn := tls.Client(raw, tlsCfg)
	if err := tlsConn.Handshake(); err != nil {
		raw.Close()
		return nil, fmt.Errorf("authd tls handshake: %w", err)
	}

	session := strings.TrimSpace(opts.Session)
	if _, err := tlsConn.Write([]byte("SESSION " + session + "\r\n")); err != nil {
		tlsConn.Close()
		return nil, fmt.Errorf("SESSION: %w", err)
	}
	if _, err := tlsConn.Write([]byte("BANNER \r\n")); err != nil {
		tlsConn.Close()
		return nil, fmt.Errorf("BANNER: %w", err)
	}

	bannerResp, err := readLine(tlsConn)
	if err != nil {
		tlsConn.Close()
		return nil, fmt.Errorf("banner response: %w", err)
	}

	nonceBytes := make([]byte, 12)
	if _, err := rand.Read(nonceBytes); err != nil {
		tlsConn.Close()
		return nil, err
	}
	nonce := base64.StdEncoding.EncodeToString(nonceBytes)

	thumbprintOK, err := thumbprintAuth(tlsConn, nonce, bannerSupportsSHA256(bannerResp))
	if err != nil {
		tlsConn.Close()
		return nil, err
	}
	plain := usesPlainNFC(opts.Service)
	if !thumbprintOK {
		if !plain {
			if err := legacyAuthdLogin(tlsConn, opts.User, opts.Password); err != nil {
				tlsConn.Close()
				return nil, err
			}
		}
	}

	// vCenter tickets use vpxa-nfc on the ESXi host. ESXi 7 serves plaintext NFC block
	// after PROXY vpxa-nfc (same as ha-nfc / PROXY nfc), not nfcssl + rewrapTLS.
	// vpxa-nfcssl / nfcssl stay on TLS.
	proxy := proxyForService(opts.Service)

	if _, err := tlsConn.Write([]byte("PROXY " + proxy + "\r\n")); err != nil {
		tlsConn.Close()
		return nil, fmt.Errorf("PROXY: %w", err)
	}
	proxyResp, err := readLine(tlsConn)
	if err != nil {
		tlsConn.Close()
		return nil, fmt.Errorf("proxy response: %w", err)
	}
	if !strings.HasPrefix(proxyResp, "200") {
		tlsConn.Close()
		return nil, fmt.Errorf("PROXY failed: %q", proxyResp)
	}

	usePlainProxy := plain
	var nfcConn net.Conn
	switch {
	case usePlainProxy:
		// ha-nfc / vpxa-nfc speak plaintext on the dup'd fd after PROXY.
		nfcConn, err = detachTLS(tlsConn)
	default:
		nfcConn, err = rewrapTLS(tlsConn, opts.Host, opts.Thumbprint, authdTLSInsecure(opts))
	}
	if err != nil {
		return nil, err
	}

	legacyHandshake := !usePlainProxy && !thumbprintOK
	if err := binaryHandshake(nfcConn, nonce, legacyHandshake, usePlainProxy); err != nil {
		nfcConn.Close()
		return nil, err
	}

	return &Conn{Conn: nfcConn, host: opts.Host}, nil
}

// sockBufBytes returns the SO_RCVBUF/SO_SNDBUF size (bytes) for NFC sockets.
//
// Single-connection NFC throughput is bounded by the TCP bandwidth-delay
// product (window / RTT). A large socket buffer requested *before* connect()
// lets window scaling be negotiated in the SYN, which is the single biggest
// factor on a high-latency link. The kernel doubles the value and clamps it to
// net.core.rmem_max / wmem_max, so raise those sysctls on the nbdkit host to
// see the full benefit. Overridable via NFC_SOCKBUF_MB (default 16, 1..256).
func sockBufBytes() int {
	mb := 16
	if v := strings.TrimSpace(os.Getenv("NFC_SOCKBUF_MB")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 256 {
			mb = n
		}
	}
	return mb * 1024 * 1024
}

// dialTCP dials TCP with a large socket buffer set before connect() (so window
// scaling is negotiated for the bandwidth-delay product) plus TCP_NODELAY.
// The options survive the fd dup in detachTLS since they live on the socket.
func dialTCP(addr string) (net.Conn, error) {
	buf := sockBufBytes()
	d := net.Dialer{
		Control: func(network, address string, c syscall.RawConn) error {
			return c.Control(func(fd uintptr) {
				_ = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_RCVBUF, buf)
				_ = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_SNDBUF, buf)
				_ = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_NODELAY, 1)
			})
		},
	}
	return d.Dial("tcp", addr)
}

func isVpxaService(service string) bool {
	return strings.Contains(strings.ToLower(service), "vpxa")
}

func isPlainNfcService(service string) bool {
	service = strings.TrimSpace(strings.ToLower(service))
	return service == "" || service == "nfc"
}

// usesPlainNFC reports whether NFC block is plaintext after PROXY.
// nfc / vpxa-nfc / ha-nfc are plaintext; any *ssl service keeps TLS.
func usesPlainNFC(service string) bool {
	s := strings.ToLower(strings.TrimSpace(service))
	if strings.Contains(s, "ssl") {
		return false
	}
	return s == "" || s == "nfc" || s == "ha-nfc" || strings.Contains(s, "vpxa")
}

func proxyForService(service string) string {
	s := strings.TrimSpace(service)
	sl := strings.ToLower(s)
	switch {
	case s == "":
		return "nfc"
	case sl == "nfc" || sl == "nfcssl" || sl == "ha-nfc" || strings.Contains(sl, "vpxa"):
		return s
	default:
		return "nfcssl"
	}
}

func proxyService(service string) string {
	return proxyForService(service)
}

func legacyAuthdLogin(conn net.Conn, user, password string) error {
	if user == "" || password == "" {
		return fmt.Errorf("legacy authd login requires user and password")
	}
	if _, err := conn.Write([]byte("USER " + user + "\r\n")); err != nil {
		return fmt.Errorf("USER: %w", err)
	}
	userResp, err := readLine(conn)
	if err != nil {
		return fmt.Errorf("USER response: %w", err)
	}
	if !strings.HasPrefix(userResp, "331") && !strings.HasPrefix(userResp, "200") && !strings.HasPrefix(userResp, "230") {
		return fmt.Errorf("USER failed: %q", userResp)
	}
	if _, err := conn.Write([]byte("PASS " + password + "\r\n")); err != nil {
		return fmt.Errorf("PASS: %w", err)
	}
	passResp, err := readLine(conn)
	if err != nil {
		return fmt.Errorf("PASS response: %w", err)
	}
	// Ticket-based sessions may answer "530 Login incorrect" even when PROXY succeeds;
	// only hard-fail on unexpected responses.
	if strings.HasPrefix(passResp, "530") {
		return nil
	}
	if !strings.HasPrefix(passResp, "200") && !strings.HasPrefix(passResp, "230") {
		return fmt.Errorf("PASS failed: %q", passResp)
	}
	return nil
}

func bannerSupportsSHA256(banner string) bool {
	return strings.Contains(banner, "SHA256 supported")
}

// thumbprintAuth mirrors VDDK CnxAuthdProtoAuthenticate: use THUMBPRINT_SHA2 when
// the authd banner advertises SHA256 support, otherwise THUMBPRINT (SHA1).
func thumbprintAuth(conn net.Conn, nonce string, useSHA2 bool) (bool, error) {
	cmd := "THUMBPRINT "
	if useSHA2 {
		cmd = "THUMBPRINT_SHA2 "
	}
	if _, err := conn.Write([]byte(cmd + nonce + "\r\n")); err != nil {
		return false, fmt.Errorf("thumbprint auth: %w", err)
	}
	resp, err := readLine(conn)
	if err != nil {
		return false, fmt.Errorf("thumbprint response: %w", err)
	}
	if strings.HasPrefix(resp, "200") {
		return true, nil
	}
	if useSHA2 && strings.HasPrefix(resp, "530") {
		if _, err := conn.Write([]byte("THUMBPRINT " + nonce + "\r\n")); err != nil {
			return false, fmt.Errorf("THUMBPRINT fallback: %w", err)
		}
		resp, err = readLine(conn)
		if err != nil {
			return false, fmt.Errorf("THUMBPRINT response: %w", err)
		}
		if strings.HasPrefix(resp, "200") {
			return true, nil
		}
	}
	if !strings.HasPrefix(resp, "530") {
		return false, fmt.Errorf("authd thumbprint auth failed: %q", resp)
	}
	return false, nil
}

const maxAuthdLine = 8192

func readLine(conn net.Conn) (string, error) {
	var buf []byte
	for {
		b := make([]byte, 1)
		n, err := conn.Read(b)
		if n == 0 && err != nil {
			return "", err
		}
		if n == 0 {
			continue
		}
		buf = append(buf, b[0])
		if len(buf) > maxAuthdLine {
			return "", fmt.Errorf("authd line too long")
		}
		if len(buf) >= 2 && buf[len(buf)-2] == '\r' && buf[len(buf)-1] == '\n' {
			return string(buf[:len(buf)-2]), nil
		}
	}
}

func tlsConfig(host, thumbprint string, insecure bool) *tls.Config {
	if insecure {
		return &tls.Config{
			ServerName:         host,
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true, //nolint:gosec
		}
	}
	if thumbprint != "" {
		return tlspin.Config(host, thumbprint)
	}
	return &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
	}
}

func setKeepalive(conn net.Conn, idle, intvl, cnt int) {
	tc, ok := conn.(*net.TCPConn)
	if !ok || idle <= 0 {
		return
	}
	_ = tc.SetKeepAlive(true)
	raw, err := tc.SyscallConn()
	if err != nil {
		return
	}
	_ = raw.Control(func(fd uintptr) {
		_ = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_KEEPIDLE, idle)
		_ = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_KEEPINTVL, intvl)
		_ = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_KEEPCNT, cnt)
	})
}

func sendFrame(conn net.Conn, data []byte) error {
	if len(data) > frameSize {
		return fmt.Errorf("frame too large: %d", len(data))
	}
	frame := make([]byte, frameSize)
	copy(frame, data)
	_, err := conn.Write(frame)
	return err
}

func recvFrame(conn net.Conn) ([]byte, error) {
	frame := make([]byte, frameSize)
	_, err := readFull(conn, frame)
	return frame, err
}

func readFull(conn net.Conn, buf []byte) (int, error) {
	n := 0
	for n < len(buf) {
		m, err := conn.Read(buf[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func authdTLSInsecure(opts DialOptions) bool {
	if opts.Thumbprint != "" {
		return false
	}
	return opts.Insecure
}

func binaryHandshake(conn net.Conn, nonce string, legacy, plainNfc bool) error {
	if err := sendFrame(conn, append([]byte{0x2b, 0, 0, 0}, []byte(nonce)...)); err != nil {
		return fmt.Errorf("handshake 0x2B: %w", err)
	}
	if !legacy {
		if err := sendFrame(conn, []byte{0x21, 0, 0, 0}); err != nil {
			return fmt.Errorf("handshake 0x21: %w", err)
		}
	}

	buf, err := recvFrame(conn)
	if err != nil {
		return fmt.Errorf("handshake response: %w", err)
	}
	if legacy {
		if buf[0] != 0x04 {
			return fmt.Errorf("unexpected legacy handshake byte 0x%02x (frame=%x)", buf[0], buf[:16])
		}
	} else {
		if buf[0] != 0x24 {
			return fmt.Errorf("unexpected handshake byte 0x%02x (frame=%x)", buf[0], buf[:16])
		}
		if buf[0x10] != 0x01 {
			return fmt.Errorf("handshake rejected")
		}
	}

	if err := sendFrame(conn, []byte{0x33, 0, 0, 0, 0x0b, 0, 0, 0}); err != nil {
		return fmt.Errorf("capability query: %w", err)
	}
	if _, err := recvFrame(conn); err != nil {
		return fmt.Errorf("capability response: %w", err)
	}

	if err := sendFrame(conn, []byte{0x36, 0, 0, 0, 0x04, 0, 0, 0, 0x07, 0, 0, 0}); err != nil {
		return fmt.Errorf("mode switch header: %w", err)
	}
	if _, err := conn.Write([]byte("vddk")); err != nil {
		return err
	}
	if _, err := conn.Write([]byte("nbdmode")); err != nil {
		return err
	}
	if !plainNfc {
		if err := sendFrame(conn, []byte{0x37, 0, 0, 0, 0x03, 0, 0, 0}); err != nil {
			return fmt.Errorf("mode version: %w", err)
		}
	}
	if err := sendFrame(conn, []byte{0x34, 0, 0, 0}); err != nil {
		return fmt.Errorf("mode ack: %w", err)
	}
	buf, err = recvFrame(conn)
	if err != nil {
		return fmt.Errorf("mode switch response: %w", err)
	}
	if buf[0] != 0x34 {
		return fmt.Errorf("mode switch failed: 0x%02x", buf[0])
	}
	return nil
}
