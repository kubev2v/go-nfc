//go:build integration

package e2e

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/kubev2v/go-nfc/pkg/nfc"
)

// Config holds vSphere connection settings from environment variables.
// Names mirror nbdkit-vddk-plugin parameters (NFC_SERVER = server=, etc.).
type Config struct {
	Server      string
	User        string
	Password    string
	Thumbprint  string
	Cookie      string
	Port        int
	NfcHostPort int
	VMName      string
	VMUUID      string
	VMMoref     string
	Snapshot    string
	Insecure    bool
	ReadBytes   int
}

// LoadConfig reads test configuration from the environment.
// Skips the test when required variables are missing.
func LoadConfig(t *testing.T) Config {
	t.Helper()

	server := strings.TrimSpace(os.Getenv("NFC_SERVER"))
	if server == "" {
		// Legacy alias
		server = strings.TrimSpace(os.Getenv("NFC_URL"))
	}

	cfg := Config{
		Server:      server,
		User:        strings.TrimSpace(os.Getenv("NFC_USER")),
		Password:    os.Getenv("NFC_PASSWORD"),
		Thumbprint:  strings.TrimSpace(os.Getenv("NFC_THUMBPRINT")),
		Cookie:      strings.TrimSpace(os.Getenv("NFC_COOKIE")),
		VMName:      strings.TrimSpace(os.Getenv("NFC_VM_NAME")),
		VMUUID:      strings.TrimSpace(os.Getenv("NFC_VM_UUID")),
		VMMoref:     strings.TrimSpace(os.Getenv("NFC_VM_MOREF")),
		Snapshot:    strings.TrimSpace(os.Getenv("NFC_SNAPSHOT")),
		Insecure:    false,
		Port:        443,
		NfcHostPort: 902,
		ReadBytes:   65536,
	}

	if cfg.Server == "" {
		t.Skip("NFC_SERVER not set")
	}
	if cfg.User == "" {
		t.Skip("NFC_USER not set")
	}
	if cfg.Password == "" {
		t.Skip("NFC_PASSWORD not set")
	}
	if cfg.VMName == "" && cfg.VMUUID == "" && cfg.VMMoref == "" {
		t.Skip("NFC_VM_NAME, NFC_VM_UUID, or NFC_VM_MOREF required")
	}

	if v := strings.TrimSpace(os.Getenv("NFC_INSECURE")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			t.Fatalf("invalid NFC_INSECURE %q: %v", v, err)
		}
		cfg.Insecure = b
	}

	if p := os.Getenv("NFC_PORT"); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			t.Fatalf("invalid NFC_PORT %q: %v", p, err)
		}
		cfg.Port = n
	}
	if p := os.Getenv("NFC_NFCHOSTPORT"); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			t.Fatalf("invalid NFC_NFCHOSTPORT %q: %v", p, err)
		}
		cfg.NfcHostPort = n
	}
	if rb := os.Getenv("NFC_READ_BYTES"); rb != "" {
		n, err := strconv.Atoi(rb)
		if err != nil {
			t.Fatalf("invalid NFC_READ_BYTES %q: %v", rb, err)
		}
		cfg.ReadBytes = n
	}

	return cfg
}

// LoadSnapshotConfig returns config for snapshot tests. Uses NFC_SNAPSHOT when
// set, otherwise the first snapshot on the target VM.
func LoadSnapshotConfig(t *testing.T) Config {
	t.Helper()
	cfg := LoadConfig(t)
	if cfg.Snapshot != "" {
		return cfg
	}

	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect for snapshot lookup: %v", err)
	}
	defer client.Close(ctx)

	name, err := client.VSphere().FirstSnapshotName(ctx)
	if err != nil {
		t.Skipf("no NFC_SNAPSHOT and no snapshots on VM: %v", err)
	}
	cfg.Snapshot = name
	t.Logf("using snapshot %q", cfg.Snapshot)
	return cfg
}

func (c Config) NFCConfig() nfc.Config {
	return nfc.Config{
		Server:      c.Server,
		User:        c.User,
		Password:    c.Password,
		Thumbprint:  c.Thumbprint,
		Cookie:      c.Cookie,
		Port:        c.Port,
		NfcHostPort: c.NfcHostPort,
		VMName:      c.VMName,
		VMUUID:      c.VMUUID,
		VMMoref:     c.VMMoref,
		Snapshot:    c.Snapshot,
		Insecure:    c.Insecure,
	}
}
