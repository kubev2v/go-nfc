//go:build integration

package e2e

import (
	"context"
	"strings"
	"testing"
)

func TestOpenEncryptedDisk(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()

	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)

	if !client.VSphere().DiskEncrypted("") {
		t.Skip("first disk is not encrypted")
	}

	disk, err := client.OpenDiskLite(ctx, "")
	if err != nil {
		t.Fatalf("open encrypted disk: %v", err)
	}
	defer disk.Close()

	if !strings.Contains(strings.ToLower(client.Ticket().Service), "ssl") {
		t.Fatalf("expected NBDSSL service, got %q", client.Ticket().Service)
	}
	buf := make([]byte, 4096)
	if _, err := disk.ReadAt(buf, 0); err != nil {
		t.Fatalf("ReadAt: %v", err)
	}
}
