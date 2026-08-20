package tlspin

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"
)

func testCert(t *testing.T) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "esxi.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	_ = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return cert
}

func TestSHA1Format(t *testing.T) {
	cert := testCert(t)
	tp := SHA1(cert)
	if len(tp) != 59 { // 20 bytes -> 20*2 + 19 colons
		t.Fatalf("thumbprint %q len=%d", tp, len(tp))
	}
	if tp[2] != ':' || tp[len(tp)-3] != ':' {
		t.Fatalf("expected colon-separated hex, got %q", tp)
	}
}

func TestConfigVerifyPeer(t *testing.T) {
	cert := testCert(t)
	cfg := Config("esxi.test", SHA1(cert))
	if cfg.ServerName != "esxi.test" || cfg.VerifyPeerCertificate == nil {
		t.Fatal("missing verifier")
	}
	if err := cfg.VerifyPeerCertificate([][]byte{cert.Raw}, nil); err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(SHA1(cert))
	if err := Config("esxi.test", lower).VerifyPeerCertificate([][]byte{cert.Raw}, nil); err != nil {
		t.Fatalf("lowercase thumbprint must match: %v", err)
	}
	bare := strings.ReplaceAll(SHA1(cert), ":", "")
	if err := Config("esxi.test", bare).VerifyPeerCertificate([][]byte{cert.Raw}, nil); err != nil {
		t.Fatalf("no-colon thumbprint must match: %v", err)
	}
	if err := cfg.VerifyPeerCertificate(nil, nil); err == nil {
		t.Fatal("expected empty peer error")
	}
	if err := cfg.VerifyPeerCertificate([][]byte{[]byte("nope")}, nil); err == nil {
		t.Fatal("expected parse error")
	}
	other := testCert(t)
	if err := cfg.VerifyPeerCertificate([][]byte{other.Raw}, nil); err == nil {
		t.Fatal("expected thumbprint mismatch")
	}
}

func TestCanonical(t *testing.T) {
	const want = "AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD"
	for _, in := range []string{
		want,
		strings.ToLower(want),
		"AABBCCDDEEFF00112233445566778899AABBCCDD",
		"aa bb cc dd ee ff 00 11 22 33 44 55 66 77 88 99 aa bb cc dd",
	} {
		if Canonical(in) != want {
			t.Fatalf("Canonical(%q) = %q", in, Canonical(in))
		}
	}
}
