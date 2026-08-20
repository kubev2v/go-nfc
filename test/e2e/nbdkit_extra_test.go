//go:build integration

package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestNbdkitPluginLargeReadMatchesLibrary(t *testing.T) {
	cfg := LoadConfig(t)
	const n = 128 * 1024
	lib := libraryPread(t, cfg, 0, n)
	srv := startNbdkit(t, cfg)
	nbd := nbdPread(t, srv.URI(), 0, n)
	if !bytesEqual(nbd, lib) {
		t.Fatal("128KiB NBD read differs from library")
	}
}

func TestNbdkitPluginSingleSession(t *testing.T) {
	cfg := LoadConfig(t)
	srv := startNbdkitWithOptions(t, cfg, false, "sessions=1", "multiconn=0", "pipeline=4")
	data := nbdPread(t, srv.URI(), 0, 4096)
	if !hasNonZeroBytes(data) {
		t.Fatal("expected data with sessions=1")
	}
	size := nbdExportSize(t, srv.URI())
	if size <= 0 {
		t.Fatal("size")
	}
}

func TestNbdkitPluginReadOffset(t *testing.T) {
	cfg := LoadConfig(t)
	off := int64(1024 * 1024)
	libSize := libraryDiskSize(t, cfg)
	if off+4096 > libSize {
		off = 0
	}
	srv := startNbdkit(t, cfg)
	a := nbdPread(t, srv.URI(), off, 4096)
	b := nbdPread(t, srv.URI(), off, 4096)
	if !bytesEqual(a, b) {
		t.Fatal("offset reads differ")
	}
}

func TestNbdkitSnapshotReadConsistency(t *testing.T) {
	cfg := LoadSnapshotConfig(t)
	srv := startNbdkitSnapshot(t, cfg)
	a := nbdPread(t, srv.URI(), 0, 4096)
	b := nbdPread(t, srv.URI(), 0, 4096)
	if !bytesEqual(a, b) {
		t.Fatal("snapshot NBD reads differ")
	}
}

func TestNbdkitExtentsMapCoversExport(t *testing.T) {
	cfg := LoadConfig(t)
	srv := startNbdkit(t, cfg)
	size := nbdExportSize(t, srv.URI())
	covered := nbdMapCovered(t, srv.URI())
	if covered != uint64(size) {
		t.Fatalf("nbdinfo --map covers %d bytes, export is %d (tail extents missing?)", covered, size)
	}
}

func TestNbdkitConcurrentPread(t *testing.T) {
	cfg := LoadConfig(t)
	srv := startNbdkitWithOptions(t, cfg, false, "sessions=1", "multiconn=0")
	const n = 4096
	type result struct {
		b   []byte
		err error
	}
	const workers = 2
	ch := make(chan result, workers)
	script := fmt.Sprintf("import sys; sys.stdout.buffer.write(h.pread(%d, 0))", n)
	for i := 0; i < workers; i++ {
		go func() {
			out, err := exec.Command("nbdsh", "-u", srv.URI(), "-c", script).Output()
			ch <- result{out, err}
		}()
	}
	var first []byte
	for i := 0; i < workers; i++ {
		r := <-ch
		if r.err != nil {
			t.Fatalf("concurrent nbdsh: %v", r.err)
		}
		if len(r.b) != n {
			t.Fatalf("read %d bytes", len(r.b))
		}
		if first == nil {
			first = r.b
			continue
		}
		if !bytesEqual(first, r.b) {
			t.Fatal("concurrent preads differ")
		}
	}
}

func TestNbdkitPasswordPlusFile(t *testing.T) {
	cfg := LoadConfig(t)
	f, err := os.CreateTemp(t.TempDir(), "pw")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(cfg.Password + "\nignored-second-line\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	cfg.Password = "+" + f.Name()
	srv := startNbdkit(t, cfg)
	if nbdExportSize(t, srv.URI()) <= 0 {
		t.Fatal("size")
	}
}

func TestNbdkitVddkLeftoverLibdir(t *testing.T) {
	cfg := LoadConfig(t)
	srv := startNbdkitWithOptions(t, cfg, false, "libdir=/opt/vmware-vix-disklib-distrib", "transports=nbd")
	if nbdExportSize(t, srv.URI()) <= 0 {
		t.Fatal("size")
	}
}

func TestNbdkitTailRead(t *testing.T) {
	cfg := LoadConfig(t)
	srv := startNbdkit(t, cfg)
	size := nbdExportSize(t, srv.URI())
	if size < 16 {
		t.Fatal("disk too small")
	}
	n := int64(16)
	data := nbdPread(t, srv.URI(), size-n, n)
	if int64(len(data)) != n {
		t.Fatalf("tail read %d", len(data))
	}
}

func TestNbdkitFileBasename(t *testing.T) {
	cfg := LoadConfig(t)
	path := libraryDiskPath(t, cfg)
	lib := libraryPread(t, cfg, 0, 4096)
	base := path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		base = path[i+1:]
	}
	srv := startNbdkitWithOptions(t, cfg, false, "file="+base)
	if nbdExportSize(t, srv.URI()) <= 0 {
		t.Fatal("size")
	}
	nbd := nbdPread(t, srv.URI(), 0, 4096)
	if !bytesEqual(nbd, lib) {
		t.Fatal("file=basename NBD read differs from library")
	}
}

func TestNbdkitPipelineOneMatchesSixteen(t *testing.T) {
	cfg := LoadConfig(t)
	const n = 128 * 1024
	a := startNbdkitWithOptions(t, cfg, false, "sessions=1", "pipeline=1", "multiconn=0")
	gotA := nbdPread(t, a.URI(), 0, n)
	if a.cmd.Process != nil {
		_ = a.cmd.Process.Kill()
		_ = a.cmd.Wait()
		a.cmd.Process = nil
	}
	time.Sleep(500 * time.Millisecond)
	b := startNbdkitWithOptions(t, cfg, false, "sessions=1", "pipeline=16", "multiconn=0")
	if !bytesEqual(gotA, nbdPread(t, b.URI(), 0, n)) {
		t.Fatal("pipeline=1 and pipeline=16 disagree")
	}
}

func TestNbdkitInsecureOn(t *testing.T) {
	cfg := LoadConfig(t)
	cfg.Insecure = false
	srv := startNbdkitWithOptions(t, cfg, false, "insecure=on")
	if nbdExportSize(t, srv.URI()) <= 0 {
		t.Fatal("size")
	}
}

func TestNbdkitSpans64KiB(t *testing.T) {
	cfg := LoadConfig(t)
	lib := libraryPread(t, cfg, 65536-512, 1024)
	srv := startNbdkit(t, cfg)
	size := nbdExportSize(t, srv.URI())
	if size < 65536+512 {
		t.Skip("disk smaller than 64KiB")
	}
	nbd := nbdPread(t, srv.URI(), 65536-512, 1024)
	if !bytesEqual(nbd, lib) {
		t.Fatal("64KiB-boundary NBD read differs from library")
	}
}

func TestNbdkitSnapshotExtentsCover(t *testing.T) {
	cfg := LoadSnapshotConfig(t)
	srv := startNbdkitSnapshot(t, cfg)
	size := nbdExportSize(t, srv.URI())
	covered := nbdMapCovered(t, srv.URI())
	if covered != uint64(size) {
		t.Fatalf("snapshot map covers %d, export %d", covered, size)
	}
}

func TestNbdkitMoref(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	moref := client.VSphere().VMRef.Value
	client.Close(ctx)
	cfg.VMName = ""
	cfg.VMUUID = ""
	cfg.VMMoref = moref
	srv := startNbdkit(t, cfg)
	if nbdExportSize(t, srv.URI()) <= 0 {
		t.Fatal("size")
	}
}

func TestNbdkitUUID(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	uuid := ""
	if client.VSphere().VM.Config != nil {
		uuid = client.VSphere().VM.Config.Uuid
	}
	client.Close(ctx)
	if uuid == "" {
		t.Skip("VM has no BIOS UUID")
	}
	cfg.VMName = ""
	cfg.VMMoref = ""
	cfg.VMUUID = uuid
	srv := startNbdkit(t, cfg)
	if nbdExportSize(t, srv.URI()) <= 0 {
		t.Fatal("size")
	}
}

func TestNbdkitUnalignedPread(t *testing.T) {
	cfg := LoadConfig(t)
	type tc struct {
		off int64
		n   int
	}
	cases := []tc{{1, 1}, {100, 100}, {511, 2}, {65536 - 1, 2}}
	libs := make([][]byte, len(cases))
	for i, c := range cases {
		libs[i] = libraryPread(t, cfg, c.off, c.n)
	}
	size := libraryDiskSize(t, cfg)
	tailOff := size - 1
	tailLib := libraryPread(t, cfg, tailOff, 1)

	srv := startNbdkit(t, cfg)
	for i, c := range cases {
		nbd := nbdPread(t, srv.URI(), c.off, int64(c.n))
		if !bytesEqual(nbd, libs[i]) {
			t.Fatalf("unaligned NBD pread off=%d n=%d differs from library", c.off, c.n)
		}
	}
	if !bytesEqual(nbdPread(t, srv.URI(), tailOff, 1), tailLib) {
		t.Fatal("NBD last-byte pread differs from library")
	}
}

func TestNbdkitMapDuringPread(t *testing.T) {
	cfg := LoadConfig(t)
	srv := startNbdkitWithOptions(t, cfg, false, "sessions=1", "multiconn=0")
	done := make(chan error, 1)
	go func() {
		_, err := exec.Command("nbdinfo", "--map", srv.URI()).CombinedOutput()
		done <- err
	}()
	for i := 0; i < 4; i++ {
		_ = nbdPread(t, srv.URI(), 0, 4096)
	}
	if err := <-done; err != nil {
		t.Fatalf("nbdinfo --map during pread: %v", err)
	}
	if nbdMapCovered(t, srv.URI()) != uint64(nbdExportSize(t, srv.URI())) {
		t.Fatal("map coverage after concurrent pread")
	}
}

func TestNbdkitMissingFile(t *testing.T) {
	cfg := LoadConfig(t)
	out := runNbdkitExpectFail(t, cfg, "file=nfc-test-does-not-exist.vmdk")
	if !strings.Contains(out, "not found") && !strings.Contains(out, "disk") {
		t.Logf("nbdkit missing file output:\n%s", out)
	}
}

func TestNbdkitThumbprint(t *testing.T) {
	cfg := LoadConfig(t)
	cfg.Insecure = false
	cfg.Thumbprint = vcenterThumbprint(t, cfg)
	srv := startNbdkit(t, cfg)
	if nbdExportSize(t, srv.URI()) <= 0 {
		t.Fatal("size")
	}
}
