package tlspin

import (
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"strings"
	"unicode"
)

// SHA1 returns a certificate thumbprint in colon-separated hex (AA:BB:...).
func SHA1(cert *x509.Certificate) string {
	sum := sha1.Sum(cert.Raw)
	return formatSHA1(sum[:])
}

func formatSHA1(sum []byte) string {
	hex := make([]string, len(sum))
	for i, b := range sum {
		hex[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(hex, ":")
}

// Canonical normalizes a SHA1 thumbprint for comparison.
// Accepts mixed case, optional colons/spaces, and bare 40-char hex.
func Canonical(tp string) string {
	var hex []rune
	for _, r := range strings.TrimSpace(tp) {
		if unicode.Is(unicode.ASCII_Hex_Digit, r) {
			hex = append(hex, unicode.ToUpper(r))
		}
	}
	if len(hex) != 40 {
		return strings.ToUpper(strings.TrimSpace(tp))
	}
	parts := make([]string, 20)
	for i := 0; i < 20; i++ {
		parts[i] = string(hex[i*2 : i*2+2])
	}
	return strings.Join(parts, ":")
}

// Config returns TLS settings that verify the peer against the expected SHA1 thumbprint.
func Config(serverName, expectedThumbprint string) *tls.Config {
	expected := Canonical(expectedThumbprint)
	return &tls.Config{
		ServerName:         serverName,
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, //nolint:gosec // thumbprint verified below
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return fmt.Errorf("no peer certificate")
			}
			cert, err := x509.ParseCertificate(rawCerts[0])
			if err != nil {
				return err
			}
			if SHA1(cert) != expected {
				return fmt.Errorf("thumbprint does not match %q", expected)
			}
			return nil
		},
	}
}
