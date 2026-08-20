//go:build integration

package e2e

import (
	"testing"
)

func TestNbdkitPluginConnect(t *testing.T) {
	cfg := LoadConfig(t)
	srv := startNbdkit(t, cfg)
	t.Logf("nbdkit serving %s", srv.URI())
}

func TestNbdkitPluginGetSize(t *testing.T) {
	cfg := LoadConfig(t)
	libSize := libraryDiskSize(t, cfg)
	srv := startNbdkit(t, cfg)

	nbdSize := nbdExportSize(t, srv.URI())
	if nbdSize != libSize {
		t.Fatalf("nbdkit size %d != library size %d", nbdSize, libSize)
	}
	t.Logf("export size %d bytes", nbdSize)
}

func TestNbdkitPluginRead(t *testing.T) {
	cfg := LoadConfig(t)
	srv := startNbdkit(t, cfg)

	n := int64(cfg.ReadBytes)
	if n > 65536 {
		n = 65536
	}
	data := nbdPread(t, srv.URI(), 0, n)
	if !hasNonZeroBytes(data) {
		t.Fatal("expected non-zero data in first NBD read")
	}
	t.Logf("read %d bytes from offset 0 via NBD", len(data))
}

func TestNbdkitPluginReadMatchesLibrary(t *testing.T) {
	cfg := LoadConfig(t)
	const n = 4096
	off := int64(32768)
	lib := libraryPread(t, cfg, off, n)
	srv := startNbdkit(t, cfg)
	nbd := nbdPread(t, srv.URI(), off, n)
	if !bytesEqual(nbd, lib) {
		t.Fatalf("NBD read differs from library at offset %d", off)
	}
	t.Logf("NBD and library agree at offset %d", off)
}

func TestNbdkitPluginReadConsistency(t *testing.T) {
	cfg := LoadConfig(t)
	srv := startNbdkit(t, cfg)

	const n = 4096
	a := nbdPread(t, srv.URI(), 0, n)
	b := nbdPread(t, srv.URI(), 0, n)
	if !bytesEqual(a, b) {
		t.Fatal("two NBD reads at offset 0 differ")
	}
}
