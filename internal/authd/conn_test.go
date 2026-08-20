package authd

import (
	"bytes"
	"crypto/tls"
	"io"
	"net"
	"testing"
	"time"
)

func TestIsVpxaService(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"vpxa-nfc", true},
		{"VPXA-NFCSSL", true},
		{"nfc", false},
		{"nfcssl", false},
		{"", false},
	}
	for _, tc := range tests {
		if got := isVpxaService(tc.in); got != tc.want {
			t.Fatalf("isVpxaService(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestIsPlainNfcService(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"", true},
		{"nfc", true},
		{" NFC ", true},
		{"nfcssl", false},
		{"vpxa-nfc", false},
	}
	for _, tc := range tests {
		if got := isPlainNfcService(tc.in); got != tc.want {
			t.Fatalf("isPlainNfcService(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestProxyService(t *testing.T) {
	if got := proxyForService(""); got != "nfc" {
		t.Fatalf("empty service: %q", got)
	}
	if got := proxyForService(" vpxa-nfc "); got != "vpxa-nfc" {
		t.Fatalf("trim: %q", got)
	}
	if got := proxyForService("vpxa-nfcssl"); got != "vpxa-nfcssl" {
		t.Fatalf("ssl proxy name: %q", got)
	}
	if got := proxyForService("nfcssl"); got != "nfcssl" {
		t.Fatalf("nfcssl: %q", got)
	}
	if got := proxyForService("mystery"); got != "nfcssl" {
		t.Fatalf("unknown service should stay on nfcssl, got %q", got)
	}
}

func TestUsesPlainNFC(t *testing.T) {
	plain := []string{"", "nfc", "NFC", " vpxa-nfc ", "VPXA-NFC", "ha-nfc"}
	for _, s := range plain {
		if !usesPlainNFC(s) {
			t.Fatalf("usesPlainNFC(%q) = false, want plaintext NFC block", s)
		}
	}
	tlsKeep := []string{"nfcssl", "NFCSSL", "vpxa-nfcssl", "VPXA-NFCSSL", "ha-nfcssl"}
	for _, s := range tlsKeep {
		if usesPlainNFC(s) {
			t.Fatalf("usesPlainNFC(%q) = true; *ssl must not detach TLS", s)
		}
	}
}

func TestBannerSupportsSHA256(t *testing.T) {
	if !bannerSupportsSHA256("220 authd SHA256 supported") {
		t.Fatal("expected SHA256 support")
	}
	if bannerSupportsSHA256("220 VMware Authentication Daemon Version 1.10") {
		t.Fatal("did not expect SHA256 support")
	}
}

func TestAuthdTLSInsecure(t *testing.T) {
	if authdTLSInsecure(DialOptions{Insecure: true, Thumbprint: "AA:BB"}) {
		t.Fatal("thumbprint should pin even when Insecure is set")
	}
	if !authdTLSInsecure(DialOptions{Insecure: true}) {
		t.Fatal("insecure without thumbprint")
	}
	if authdTLSInsecure(DialOptions{}) {
		t.Fatal("default must verify")
	}
}

func TestTLSConfig(t *testing.T) {
	insecure := tlsConfig("esxi", "", true)
	if !insecure.InsecureSkipVerify || insecure.ServerName != "esxi" {
		t.Fatalf("insecure cfg: %+v", insecure)
	}
	pinned := tlsConfig("esxi", "AA:BB:CC", false)
	if pinned.VerifyPeerCertificate == nil {
		t.Fatal("expected thumbprint verifier")
	}
	plain := tlsConfig("esxi", "", false)
	if plain.InsecureSkipVerify || plain.ServerName != "esxi" || plain.MinVersion != tls.VersionTLS12 {
		t.Fatalf("plain cfg: %+v", plain)
	}
}

func TestReadLine(t *testing.T) {
	c1, c2 := net.Pipe()
	t.Cleanup(func() { c1.Close(); c2.Close() })
	go func() { _, _ = c2.Write([]byte("200 OK\r\nNEXT")) }()
	line, err := readLine(c1)
	if err != nil {
		t.Fatal(err)
	}
	if line != "200 OK" {
		t.Fatalf("line = %q", line)
	}
}

func TestReadLineTooLong(t *testing.T) {
	c1, c2 := net.Pipe()
	t.Cleanup(func() { c1.Close(); c2.Close() })
	go func() {
		_, _ = c2.Write(bytes.Repeat([]byte("A"), maxAuthdLine+2))
	}()
	if _, err := readLine(c1); err == nil {
		t.Fatal("expected line-too-long, not a hang or silent accept")
	}
}

func TestSendRecvFrame(t *testing.T) {
	c1, c2 := net.Pipe()
	t.Cleanup(func() { c1.Close(); c2.Close() })
	go func() {
		buf, err := recvFrame(c2)
		if err != nil {
			return
		}
		buf[0] = 0x24
		_ = sendFrame(c2, buf[:4])
	}()
	if err := sendFrame(c1, []byte{0x2b, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	got, err := recvFrame(c1)
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != 0x24 {
		t.Fatalf("got 0x%02x", got[0])
	}
}

func TestSendFrameTooLarge(t *testing.T) {
	if err := sendFrame(&discardConn{}, make([]byte, frameSize+1)); err == nil {
		t.Fatal("expected frame too large")
	}
}

type discardConn struct{ net.Conn }

func (discardConn) Write([]byte) (int, error)        { return 0, nil }
func (discardConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (discardConn) Close() error                     { return nil }
func (discardConn) LocalAddr() net.Addr              { return nil }
func (discardConn) RemoteAddr() net.Addr             { return nil }
func (discardConn) SetDeadline(time.Time) error      { return nil }
func (discardConn) SetReadDeadline(time.Time) error  { return nil }
func (discardConn) SetWriteDeadline(time.Time) error { return nil }

func TestLegacyAuthdLogin(t *testing.T) {
	if err := legacyAuthdLogin(&discardConn{}, "", "x"); err == nil {
		t.Fatal("expected missing credentials")
	}

	c1, c2 := net.Pipe()
	t.Cleanup(func() { c1.Close(); c2.Close() })
	go func() {
		_, _ = readLine(c2) // USER
		_, _ = c2.Write([]byte("331 password\r\n"))
		_, _ = readLine(c2) // PASS
		_, _ = c2.Write([]byte("530 Login incorrect\r\n"))
	}()
	if err := legacyAuthdLogin(c1, "root", "secret"); err != nil {
		t.Fatalf("530 should be tolerated: %v", err)
	}

	c3, c4 := net.Pipe()
	t.Cleanup(func() { c3.Close(); c4.Close() })
	go func() {
		_, _ = readLine(c4)
		_, _ = c4.Write([]byte("331 password\r\n"))
		_, _ = readLine(c4)
		_, _ = c4.Write([]byte("230 logged in\r\n"))
	}()
	if err := legacyAuthdLogin(c3, "root", "secret"); err != nil {
		t.Fatal(err)
	}

	c5, c6 := net.Pipe()
	t.Cleanup(func() { c5.Close(); c6.Close() })
	go func() {
		_, _ = readLine(c6)
		_, _ = c6.Write([]byte("500 nope\r\n"))
	}()
	if err := legacyAuthdLogin(c5, "root", "secret"); err == nil {
		t.Fatal("expected USER failure")
	}
}

func TestThumbprintAuth(t *testing.T) {
	c1, c2 := net.Pipe()
	t.Cleanup(func() { c1.Close(); c2.Close() })
	go func() {
		line, _ := readLine(c2)
		if line != "THUMBPRINT_SHA2 nonce" {
			return
		}
		_, _ = c2.Write([]byte("530 no\r\n"))
		line, _ = readLine(c2)
		if line != "THUMBPRINT nonce" {
			return
		}
		_, _ = c2.Write([]byte("200 AA:BB\r\n"))
	}()
	ok, err := thumbprintAuth(c1, "nonce", true)
	if err != nil || !ok {
		t.Fatalf("sha2 fallback: ok=%v err=%v", ok, err)
	}

	c3, c4 := net.Pipe()
	t.Cleanup(func() { c3.Close(); c4.Close() })
	go func() {
		_, _ = readLine(c4)
		_, _ = c4.Write([]byte("530 no\r\n"))
	}()
	ok, err = thumbprintAuth(c3, "nonce", false)
	if err != nil || ok {
		t.Fatalf("sha1 530: ok=%v err=%v", ok, err)
	}

	c5, c6 := net.Pipe()
	t.Cleanup(func() { c5.Close(); c6.Close() })
	go func() {
		_, _ = readLine(c6)
		_, _ = c6.Write([]byte("500 boom\r\n"))
	}()
	if _, err := thumbprintAuth(c5, "nonce", false); err == nil {
		t.Fatal("expected unexpected response error")
	}
}

func TestBinaryHandshakePlainNFC(t *testing.T) {
	c1, c2 := net.Pipe()
	t.Cleanup(func() { c1.Close(); c2.Close() })
	errCh := make(chan error, 1)
	go func() { errCh <- binaryHandshake(c1, "nonce", false, true) }()

	frame, err := recvFrame(c2) // 0x2B
	if err != nil {
		t.Fatal(err)
	}
	if frame[0] != 0x2b {
		t.Fatalf("want 0x2b, got 0x%02x", frame[0])
	}
	frame, err = recvFrame(c2) // 0x21
	if err != nil {
		t.Fatal(err)
	}
	if frame[0] != 0x21 {
		t.Fatalf("want 0x21, got 0x%02x", frame[0])
	}
	resp := make([]byte, frameSize)
	resp[0] = 0x24
	resp[0x10] = 0x01
	if _, err := c2.Write(resp); err != nil {
		t.Fatal(err)
	}
	if _, err := recvFrame(c2); err != nil { // 0x33
		t.Fatal(err)
	}
	if _, err := c2.Write(make([]byte, frameSize)); err != nil {
		t.Fatal(err)
	}
	if _, err := recvFrame(c2); err != nil { // 0x36
		t.Fatal(err)
	}
	vddk := make([]byte, 4)
	if _, err := io.ReadFull(c2, vddk); err != nil {
		t.Fatal(err)
	}
	if string(vddk) != "vddk" {
		t.Fatalf("mode %q", vddk)
	}
	nbd := make([]byte, 7)
	if _, err := io.ReadFull(c2, nbd); err != nil {
		t.Fatal(err)
	}
	if string(nbd) != "nbdmode" {
		t.Fatalf("mode %q", nbd)
	}
	if _, err := recvFrame(c2); err != nil { // 0x34 ack, no 0x37
		t.Fatal(err)
	}
	ack := make([]byte, frameSize)
	ack[0] = 0x34
	if _, err := c2.Write(ack); err != nil {
		t.Fatal(err)
	}
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
}

func TestBinaryHandshakeSSLSendsModeVersion(t *testing.T) {
	c1, c2 := net.Pipe()
	t.Cleanup(func() { c1.Close(); c2.Close() })
	errCh := make(chan error, 1)
	go func() { errCh <- binaryHandshake(c1, "nonce", false, false) }()

	if _, err := recvFrame(c2); err != nil { // 0x2B
		t.Fatal(err)
	}
	if _, err := recvFrame(c2); err != nil { // 0x21
		t.Fatal(err)
	}
	resp := make([]byte, frameSize)
	resp[0] = 0x24
	resp[0x10] = 0x01
	if _, err := c2.Write(resp); err != nil {
		t.Fatal(err)
	}
	if _, err := recvFrame(c2); err != nil { // 0x33
		t.Fatal(err)
	}
	if _, err := c2.Write(make([]byte, frameSize)); err != nil {
		t.Fatal(err)
	}
	if _, err := recvFrame(c2); err != nil { // 0x36
		t.Fatal(err)
	}
	if _, err := io.ReadFull(c2, make([]byte, 4)); err != nil { // vddk
		t.Fatal(err)
	}
	if _, err := io.ReadFull(c2, make([]byte, 7)); err != nil { // nbdmode
		t.Fatal(err)
	}
	frame, err := recvFrame(c2) // 0x37 required on nfcssl
	if err != nil {
		t.Fatal(err)
	}
	if frame[0] != 0x37 {
		t.Fatalf("nfcssl handshake must send 0x37 mode version, got 0x%02x", frame[0])
	}
	if _, err := recvFrame(c2); err != nil { // 0x34
		t.Fatal(err)
	}
	ack := make([]byte, frameSize)
	ack[0] = 0x34
	if _, err := c2.Write(ack); err != nil {
		t.Fatal(err)
	}
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
}

func TestSetKeepaliveNonTCP(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	setKeepalive(c1, 10, 1, 1) // must not panic
}

func TestDialAddr(t *testing.T) {
	if got := dialAddr("10.6.46.28", 902); got != "10.6.46.28:902" {
		t.Fatalf("ipv4: %s", got)
	}
	if got := dialAddr("2001:db8::1", 902); got != "[2001:db8::1]:902" {
		t.Fatalf("ipv6: %s", got)
	}
}
