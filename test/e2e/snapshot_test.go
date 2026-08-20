//go:build integration

package e2e

import (
	"context"
	"testing"

	"github.com/kubev2v/go-nfc/pkg/nfc"
)

func TestOpenDiskAtSnapshot(t *testing.T) {
	cfg := LoadSnapshotConfig(t)
	ctx := context.Background()

	base, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	livePath, err := base.VSphere().FirstDiskPath()
	base.Close(ctx)
	if err != nil {
		t.Fatalf("live disk path: %v", err)
	}

	snapCfg := cfg.NFCConfig()
	snapCfg.Snapshot = cfg.Snapshot
	client, err := nfc.Connect(ctx, snapCfg)
	if err != nil {
		t.Fatalf("connect with snapshot: %v", err)
	}
	defer client.Close(ctx)

	disk, err := client.OpenDisk(ctx, livePath)
	if err != nil {
		t.Fatalf("open disk at snapshot: %v", err)
	}
	defer disk.Close()

	if disk.Path() == "" {
		t.Fatal("snapshot disk path empty")
	}
	if disk.Size() <= 0 {
		t.Fatal("snapshot disk size must be positive")
	}
	t.Logf("snapshot %q opened %q size=%d", cfg.Snapshot, disk.Path(), disk.Size())
}

func TestReadDiskAtSnapshot(t *testing.T) {
	cfg := LoadSnapshotConfig(t)
	ctx := context.Background()

	snapCfg := cfg.NFCConfig()
	snapCfg.Snapshot = cfg.Snapshot
	client, err := nfc.Connect(ctx, snapCfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)

	disk, err := client.OpenDisk(ctx, "")
	if err != nil {
		t.Fatalf("open disk: %v", err)
	}
	defer disk.Close()

	buf := make([]byte, 4096)
	if _, err := disk.ReadAt(buf, 0); err != nil {
		t.Fatalf("read at 0: %v", err)
	}
	if !hasNonZero(buf) {
		t.Fatal("expected non-zero data reading snapshot disk")
	}
}

func TestSnapshotDiskPathMatchesLiveDiskID(t *testing.T) {
	cfg := LoadSnapshotConfig(t)
	ctx := context.Background()

	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)

	livePath, err := client.VSphere().FirstDiskPath()
	if err != nil {
		t.Fatalf("live disk path: %v", err)
	}
	snapPath, err := client.VSphere().SnapshotDiskPath(ctx, cfg.Snapshot, livePath)
	if err != nil {
		t.Fatalf("snapshot disk path: %v", err)
	}
	if snapPath == "" {
		t.Fatal("resolved snapshot path empty")
	}
	t.Logf("live %q -> snapshot %q", livePath, snapPath)
}
