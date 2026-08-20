//go:build integration

package e2e

import (
	"context"
	"testing"

	"github.com/kubev2v/go-nfc/pkg/nfc"
)

func TestConnect(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()

	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)

	vs := client.VSphere()
	if vs.VM.Name == "" {
		t.Fatal("vm name empty")
	}
	t.Logf("connected to vm %q (moRef=%s)", vs.VM.Name, vs.VMRef.Value)
}

func TestNfcGetVmFiles(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()

	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)

	ticket := client.Ticket()
	if ticket.Port == 0 {
		t.Fatal("ticket port is zero")
	}
	if ticket.SessionID == "" {
		t.Fatal("ticket session id empty")
	}
	if ticket.SSLThumbprint == "" {
		t.Fatal("ticket thumbprint empty")
	}
	t.Logf("nfc ticket: host=%s port=%d session=%s", ticket.NfcHost, ticket.Port, ticket.SessionID)
}

func TestOpenDisk(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()

	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)

	disk, err := client.OpenDisk(ctx, "")
	if err != nil {
		t.Fatalf("open disk: %v", err)
	}
	defer disk.Close()

	if disk.Path() == "" {
		t.Fatal("disk path empty")
	}
	if disk.SectorSize() == 0 {
		t.Fatal("sector size zero")
	}
	if disk.Size() <= 0 {
		t.Fatal("disk size must be positive")
	}

	meta := disk.Metadata()
	if len(meta) == 0 {
		t.Fatal("expected metadata keys")
	}
	t.Logf("opened %q size=%d sector=%d", disk.Path(), disk.Size(), disk.SectorSize())
}

func TestReadDisk(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()

	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)

	disk, err := client.OpenDisk(ctx, "")
	if err != nil {
		t.Fatalf("open disk: %v", err)
	}
	defer disk.Close()

	n := cfg.ReadBytes
	buf := make([]byte, n)
	read, err := disk.ReadAt(buf, 0)
	if err != nil {
		t.Fatalf("read at 0: %v", err)
	}
	if read != n {
		t.Fatalf("read %d bytes, want %d", read, n)
	}
	if !hasNonZero(buf) {
		t.Fatal("expected some non-zero data in first read")
	}
	t.Logf("read %d bytes from offset 0", read)
}

func TestReadAtOffset(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()

	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)

	disk, err := client.OpenDisk(ctx, "")
	if err != nil {
		t.Fatalf("open disk: %v", err)
	}
	defer disk.Close()

	const chunk = 4096
	off := int64(disk.SectorSize()) * 64
	if off+chunk > disk.Size() {
		off = 0
	}

	a := make([]byte, chunk)
	b := make([]byte, chunk)
	if _, err := disk.ReadAt(a, off); err != nil {
		t.Fatalf("read a: %v", err)
	}
	if _, err := disk.ReadAt(b, off); err != nil {
		t.Fatalf("read b: %v", err)
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("reads differ at byte %d", i)
		}
	}
	t.Logf("consistent read at offset %d", off)
}

func TestDiskSize(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()

	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)

	disk, err := client.OpenDisk(ctx, "")
	if err != nil {
		t.Fatalf("open disk: %v", err)
	}
	defer disk.Close()

	vs := client.VSphere()
	expected, err := vs.DiskCapacityBytes(disk.Path())
	if err != nil {
		t.Fatalf("vsphere capacity: %v", err)
	}
	if disk.Size() != expected {
		t.Fatalf("nfc size %d != vsphere capacity %d", disk.Size(), expected)
	}
	t.Logf("disk size matches vsphere: %d bytes", disk.Size())
}

func connectClient(ctx context.Context, cfg Config) (*nfc.Client, error) {
	return nfc.Connect(ctx, cfg.NFCConfig())
}

func hasNonZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return true
		}
	}
	return false
}
