//go:build integration

package e2e

import (
	"testing"
)

func TestNbdkitSnapshotConnect(t *testing.T) {
	cfg := LoadSnapshotConfig(t)
	srv := startNbdkitSnapshot(t, cfg)
	t.Logf("nbdkit snapshot export %s", srv.URI())
}

func TestNbdkitSnapshotGetSize(t *testing.T) {
	cfg := LoadSnapshotConfig(t)
	srv := startNbdkitSnapshot(t, cfg)

	nbdSize := nbdExportSize(t, srv.URI())
	libSize := librarySnapshotDiskSize(t, cfg)
	if nbdSize != libSize {
		t.Fatalf("nbdkit snapshot size %d != library size %d", nbdSize, libSize)
	}
	t.Logf("snapshot export size %d bytes", nbdSize)
}

func TestNbdkitSnapshotRead(t *testing.T) {
	cfg := LoadSnapshotConfig(t)
	srv := startNbdkitSnapshot(t, cfg)

	data := nbdPread(t, srv.URI(), 0, 4096)
	if !hasNonZeroBytes(data) {
		t.Fatal("expected non-zero data in snapshot NBD read")
	}
}

func TestNbdkitSnapshotReadMatchesLibrary(t *testing.T) {
	cfg := LoadSnapshotConfig(t)
	srv := startNbdkitSnapshot(t, cfg)

	const n = 4096
	off := int64(32768)
	nbd := nbdPread(t, srv.URI(), off, n)
	lib := librarySnapshotPread(t, cfg, off, n)
	if !bytesEqual(nbd, lib) {
		t.Fatalf("snapshot NBD read differs from library at offset %d", off)
	}
}
