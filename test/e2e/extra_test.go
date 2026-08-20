//go:build integration

package e2e

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kubev2v/go-nfc/internal/tlspin"
	"github.com/kubev2v/go-nfc/pkg/nfc"
	"github.com/vmware/govmomi/vim25/types"
)

func TestOpenDiskLite(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)

	disk, err := client.OpenDiskLite(ctx, "")
	if err != nil {
		t.Fatalf("open lite: %v", err)
	}
	defer disk.Close()
	if disk.Size() <= 0 {
		t.Fatal("size")
	}
	if len(disk.Metadata()) != 0 {
		t.Fatalf("lite should skip metadata, got %v", disk.Metadata())
	}
}

func TestReadLarge(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := nfc.Connect(ctx, cfg.NFCConfig())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)
	disk, err := client.OpenDiskLite(ctx, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer disk.Close()

	n := 128 * 1024
	if int64(n) > disk.Size() {
		n = int(disk.Size())
	}
	buf := make([]byte, n)
	got, err := disk.ReadAt(buf, 0)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got != n {
		t.Fatalf("read %d want %d", got, n)
	}
}

func TestReadAtEndAndOutOfRange(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)
	disk, err := client.OpenDiskLite(ctx, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer disk.Close()

	buf := make([]byte, 512)
	n, err := disk.ReadAt(buf, disk.Size()-16)
	if err != nil {
		t.Fatalf("tail read: %v", err)
	}
	if n != 16 {
		t.Fatalf("tail n=%d", n)
	}
	if _, err := disk.ReadAt(buf, disk.Size()); err == nil {
		t.Fatal("expected out of range at EOF")
	}
	if _, err := disk.ReadAt(buf, -1); err == nil {
		t.Fatal("expected out of range negative")
	}
}

func TestTicketService(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)
	svc := client.Ticket().Service
	if svc != "nfc" && svc != "vpxa-nfc" && svc != "nfcssl" && svc != "vpxa-nfcssl" {
		t.Fatalf("unexpected NFC service %q", svc)
	}
	t.Logf("ticket service=%q host=%s", svc, client.Ticket().NfcHost)
}

func TestCloseIdempotent(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	disk, err := client.OpenDiskLite(ctx, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := disk.Close(); err != nil {
		t.Fatal(err)
	}
	if err := disk.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	_ = client.Close(ctx)
	_ = client.Close(ctx)
}

func TestConnectCanceled(t *testing.T) {
	cfg := LoadConfig(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() {
		_, err := connectClient(ctx, cfg)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Connect with canceled context succeeded")
		}
		if !errors.Is(err, context.Canceled) && !strings.Contains(err.Error(), "canceled") {
			t.Logf("canceled connect: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Connect ignored canceled context")
	}
}

func TestConnectDeadline(t *testing.T) {
	cfg := LoadConfig(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := connectClient(ctx, cfg)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Connect with 1ms deadline succeeded")
		}
		t.Logf("deadline connect: %v", err)
	case <-time.After(20 * time.Second):
		t.Fatal("Connect ignored deadline")
	}
}

func TestDiskCloseDuringReadAt(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)
	disk, err := client.OpenDiskLite(ctx, "")
	if err != nil {
		t.Fatal(err)
	}

	n := 256 * 1024
	if disk.Size() < int64(n) {
		n = int(disk.Size())
	}
	if n < 512 {
		t.Skip("disk too small")
	}

	readDone := make(chan error, 1)
	go func() {
		_, err := disk.ReadAt(make([]byte, n), 0)
		readDone <- err
	}()
	closeErr := disk.Close()
	var readErr error
	select {
	case readErr = <-readDone:
	case <-time.After(30 * time.Second):
		t.Fatal("ReadAt hung during Disk.Close")
	}
	if closeErr != nil {
		t.Fatalf("Close: %v", closeErr)
	}
	t.Logf("racy ReadAt err=%v", readErr)
	if _, err := disk.ReadAt(make([]byte, 512), 0); err == nil {
		t.Fatal("ReadAt after Close succeeded")
	}
}

func TestClientCloseDuringReadAt(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	disk, err := client.OpenDiskLite(ctx, "")
	if err != nil {
		t.Fatal(err)
	}

	n := 1024 * 1024
	if disk.Size() < int64(n) {
		n = int(disk.Size())
	}
	if n < 512 {
		client.Close(ctx)
		t.Skip("disk too small")
	}

	readDone := make(chan error, 1)
	go func() {
		_, err := disk.ReadAt(make([]byte, n), 0)
		readDone <- err
	}()
	time.Sleep(2 * time.Millisecond)
	closeDone := make(chan error, 1)
	go func() { closeDone <- client.Close(ctx) }()

	var readErr, closeErr error
	gotRead, gotClose := false, false
	deadline := time.After(30 * time.Second)
	for !gotRead || !gotClose {
		select {
		case readErr = <-readDone:
			gotRead = true
		case closeErr = <-closeDone:
			gotClose = true
		case <-deadline:
			t.Fatal("ReadAt or Client.Close hung")
		}
	}
	t.Logf("ReadAt err=%v Close err=%v", readErr, closeErr)
	if _, err := disk.ReadAt(make([]byte, 512), 0); err == nil {
		t.Fatal("ReadAt after Client.Close succeeded")
	}
}

func TestQueryAllocatedBlocksLive(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)
	disk, err := client.OpenDiskLite(ctx, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer disk.Close()
	ext, err := disk.QueryAllocatedBlocks()
	if err != nil {
		t.Skipf("QueryAllocatedBlocks not supported: %v", err)
	}
	if len(ext) == 0 {
		t.Fatal("expected at least one extent")
	}
	var covered uint64
	var pos uint64
	for i, e := range ext {
		if e.Offset != pos {
			t.Fatalf("extent gap at %d: %+v", i, e)
		}
		covered += e.Length
		pos += e.Length
	}
	if covered != uint64(disk.Size()) {
		t.Fatalf("extents cover %d, disk size %d", covered, disk.Size())
	}
	t.Logf("%d extents covering %d bytes", len(ext), covered)
}

func TestPipelineDepthConfig(t *testing.T) {
	cfg := LoadConfig(t)
	nfcCfg := cfg.NFCConfig()
	nfcCfg.ReadPipelineDepth = 8
	ctx := context.Background()
	client, err := nfc.Connect(ctx, nfcCfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)
	disk, err := client.OpenDiskLite(ctx, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer disk.Close()
	buf := make([]byte, 65536*3)
	if int64(len(buf)) > disk.Size() {
		buf = buf[:disk.Size()]
	}
	n, err := disk.ReadAt(buf, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(buf) {
		t.Fatalf("n=%d", n)
	}
}

func TestOpenDiskByBasename(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)
	full, err := client.VSphere().FirstDiskPath()
	if err != nil {
		t.Fatal(err)
	}
	base := full
	if i := strings.LastIndex(full, "/"); i >= 0 {
		base = full[i+1:]
	}
	disk, err := client.OpenDiskLite(ctx, base)
	if err != nil {
		t.Fatalf("open by basename %q: %v", base, err)
	}
	defer disk.Close()
	if disk.Size() <= 0 {
		t.Fatal("size")
	}
}

func TestConnectByMoref(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	moref := client.VSphere().VMRef.Value
	client.Close(ctx)
	if moref == "" {
		t.Fatal("empty moref")
	}

	byRef := cfg.NFCConfig()
	byRef.VMName = ""
	byRef.VMUUID = ""
	byRef.VMMoref = moref
	c2, err := nfc.Connect(ctx, byRef)
	if err != nil {
		t.Fatalf("connect by moref=%s: %v", moref, err)
	}
	defer c2.Close(ctx)
	if c2.VSphere().VMRef.Value != moref {
		t.Fatalf("got %s want %s", c2.VSphere().VMRef.Value, moref)
	}
}

func TestReadSpans64KiBBoundary(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)
	disk, err := client.OpenDiskLite(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if disk.Size() < 65536+512 {
		t.Skip("disk smaller than 64KiB")
	}
	buf := make([]byte, 1024)
	n, err := disk.ReadAt(buf, 65536-512)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1024 {
		t.Fatalf("n=%d", n)
	}
}

func TestConnectByUUID(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	uuid := ""
	if client.VSphere().VM.Config != nil {
		uuid = client.VSphere().VM.Config.Uuid
	}
	name := client.VSphere().VM.Name
	client.Close(ctx)
	if uuid == "" {
		t.Skip("VM has no BIOS UUID")
	}

	byUUID := cfg.NFCConfig()
	byUUID.VMName = ""
	byUUID.VMMoref = ""
	byUUID.VMUUID = uuid
	c2, err := nfc.Connect(ctx, byUUID)
	if err != nil {
		t.Fatalf("connect by uuid=%s: %v", uuid, err)
	}
	defer c2.Close(ctx)
	if c2.VSphere().VM.Name != name {
		t.Fatalf("uuid resolved %q want %q", c2.VSphere().VM.Name, name)
	}
}

func TestOpenMissingDisk(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)
	if _, err := client.OpenDiskLite(ctx, "nfc-test-does-not-exist.vmdk"); err == nil {
		t.Fatal("missing disk must fail")
	}
}

func TestUnalignedMidDiskMatchesSector(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)
	disk, err := client.OpenDiskLite(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if disk.Size() < 512 {
		t.Skip("disk smaller than one sector")
	}

	sector := make([]byte, 512)
	if _, err := disk.ReadAt(sector, 0); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 100)
	n, err := disk.ReadAt(got, 100)
	if err != nil {
		t.Fatal(err)
	}
	if n != 100 {
		t.Fatalf("n=%d", n)
	}
	if !bytes.Equal(got, sector[100:200]) {
		t.Fatal("unaligned read must match the containing sector")
	}
}

func TestUnalignedBlockEdges(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)
	disk, err := client.OpenDiskLite(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if disk.Size() < 65536+512 {
		t.Skip("need >64KiB disk")
	}

	sector0 := make([]byte, 512)
	if _, err := disk.ReadAt(sector0, 0); err != nil {
		t.Fatal(err)
	}
	one := make([]byte, 1)
	n, err := disk.ReadAt(one, 1)
	if err != nil || n != 1 {
		t.Fatalf("1-byte at 1: n=%d err=%v", n, err)
	}
	if one[0] != sector0[1] {
		t.Fatal("1-byte at offset 1 mismatches sector")
	}

	span := make([]byte, 2)
	n, err = disk.ReadAt(span, 511)
	if err != nil || n != 2 {
		t.Fatalf("cross-sector 511,2: n=%d err=%v", n, err)
	}
	sec1 := make([]byte, 512)
	if _, err := disk.ReadAt(sec1, 512); err != nil {
		t.Fatal(err)
	}
	if span[0] != sector0[511] || span[1] != sec1[0] {
		t.Fatal("read at 511 spanning 2 sectors mismatch")
	}

	cross64 := make([]byte, 2)
	n, err = disk.ReadAt(cross64, 65536-1)
	if err != nil || n != 2 {
		t.Fatalf("64KiB-1,2: n=%d err=%v", n, err)
	}
	left := make([]byte, 512)
	right := make([]byte, 512)
	if _, err := disk.ReadAt(left, 65536-512); err != nil {
		t.Fatal(err)
	}
	if _, err := disk.ReadAt(right, 65536); err != nil {
		t.Fatal(err)
	}
	if cross64[0] != left[511] || cross64[1] != right[0] {
		t.Fatal("unaligned 64KiB boundary mismatch")
	}

	last := make([]byte, 1)
	n, err = disk.ReadAt(last, disk.Size()-1)
	if err != nil || n != 1 {
		t.Fatalf("last byte: n=%d err=%v", n, err)
	}
	t.Logf("unaligned edges ok size=%d last=%#x", disk.Size(), last[0])
}

func TestOpenEnvDisks(t *testing.T) {
	spec := strings.TrimSpace(os.Getenv("NFC_DISK"))
	if spec == "" {
		t.Skip("NFC_DISK not set")
	}
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)
	for _, path := range strings.Split(spec, ",") {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		disk, err := client.OpenDiskLite(ctx, path)
		if err != nil {
			t.Fatalf("open %q: %v", path, err)
		}
		ext, err := disk.QueryAllocatedBlocks()
		if err != nil {
			disk.Close()
			t.Fatalf("extents %q: %v", path, err)
		}
		var covered uint64
		for _, e := range ext {
			covered += e.Length
		}
		if covered != uint64(disk.Size()) {
			disk.Close()
			t.Fatalf("%q extents cover %d want %d (%d extents)", path, covered, disk.Size(), len(ext))
		}
		n := 1
		if disk.Size() >= 100 {
			n = 100
		}
		buf := make([]byte, n)
		off := int64(0)
		if disk.Size() > 512 {
			off = 100
			if off+int64(n) > disk.Size() {
				off = disk.Size() - int64(n)
			}
		}
		got, err := disk.ReadAt(buf, off)
		cerr := disk.Close()
		if err != nil {
			t.Fatalf("read %q: %v", path, err)
		}
		if got != n {
			t.Fatalf("read %q n=%d want %d", path, got, n)
		}
		if cerr != nil {
			t.Fatal(cerr)
		}
		t.Logf("opened %q size=%d extents=%d covered=%d unaligned_off=%d", path, disk.Size(), len(ext), covered, off)
	}
}

func TestConcurrentReadAt(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)
	disk, err := client.OpenDiskLite(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()

	const n, workers = 4096, 8
	first := make([]byte, n)
	if _, err := disk.ReadAt(first, 0); err != nil {
		t.Fatal(err)
	}
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, n)
			got, err := disk.ReadAt(buf, 0)
			if err != nil {
				errCh <- err
				return
			}
			if got != n || !bytes.Equal(buf, first) {
				errCh <- fmt.Errorf("concurrent ReadAt mismatch")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func vcenterThumbprint(t *testing.T, cfg Config) string {
	t.Helper()
	addr := net.JoinHostPort(cfg.Server, strconv.Itoa(cfg.Port))
	conn, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("tls dial vcenter: %v", err)
	}
	defer conn.Close()
	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		t.Fatal("no vcenter peer certificate")
	}
	return tlspin.SHA1(certs[0])
}

func TestConnectThumbprint(t *testing.T) {
	cfg := LoadConfig(t)
	nfcCfg := cfg.NFCConfig()
	nfcCfg.Insecure = false
	nfcCfg.Thumbprint = vcenterThumbprint(t, cfg)
	ctx := context.Background()
	client, err := nfc.Connect(ctx, nfcCfg)
	if err != nil {
		t.Fatalf("connect with vcenter thumbprint: %v", err)
	}
	defer client.Close(ctx)
	if client.Ticket() == nil || client.Ticket().SessionID == "" {
		t.Fatal("ticket")
	}
}

func TestConnectWrongThumbprint(t *testing.T) {
	cfg := LoadConfig(t)
	nfcCfg := cfg.NFCConfig()
	nfcCfg.Insecure = false
	nfcCfg.Thumbprint = "00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33"
	ctx := context.Background()
	if _, err := nfc.Connect(ctx, nfcCfg); err == nil {
		t.Fatal("wrong vcenter thumbprint must fail")
	}
}

func TestOpenEveryDisk(t *testing.T) {
	cfg := LoadConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close(ctx)
	if client.VSphere().VM.Config == nil {
		t.Fatal("vm has no config")
	}
	var paths []string
	for _, dev := range client.VSphere().VM.Config.Hardware.Device {
		disk, ok := dev.(*types.VirtualDisk)
		if !ok || disk.Backing == nil {
			continue
		}
		switch b := disk.Backing.(type) {
		case *types.VirtualDiskFlatVer2BackingInfo:
			paths = append(paths, b.FileName)
			t.Logf("disk %s cap=%d sharing=%s", b.FileName, disk.CapacityInBytes, b.Sharing)
		case *types.VirtualDiskSparseVer2BackingInfo:
			paths = append(paths, b.FileName)
		}
	}
	if len(paths) == 0 {
		t.Fatal("no disks")
	}
	for i, path := range paths {
		disk, err := client.OpenDiskLite(ctx, path)
		if err != nil {
			t.Fatalf("open disk %d %q: %v", i, path, err)
		}
		if disk.Size() <= 0 {
			disk.Close()
			t.Fatalf("disk %d size", i)
		}
		buf := make([]byte, 4096)
		if int64(len(buf)) > disk.Size() {
			buf = buf[:disk.Size()]
		}
		n, err := disk.ReadAt(buf, 0)
		cerr := disk.Close()
		if err != nil {
			t.Fatalf("read disk %d %q: %v", i, path, err)
		}
		if n != len(buf) {
			t.Fatalf("disk %d short read %d", i, n)
		}
		if cerr != nil {
			t.Fatalf("close disk %d: %v", i, cerr)
		}
		t.Logf("opened+read disk %d %q size=%d", i, disk.Path(), disk.Size())
	}
}

func TestSnapshotByMoref(t *testing.T) {
	cfg := LoadSnapshotConfig(t)
	ctx := context.Background()
	client, err := connectClient(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	ref, err := client.VSphere().ResolveSnapshot(ctx, cfg.Snapshot)
	client.Close(ctx)
	if err != nil {
		t.Fatalf("resolve snapshot %q: %v", cfg.Snapshot, err)
	}
	t.Logf("snapshot %q -> %s", cfg.Snapshot, ref.Value)

	byRef := cfg.NFCConfig()
	byRef.Snapshot = ref.Value
	c2, err := nfc.Connect(ctx, byRef)
	if err != nil {
		t.Fatalf("connect snapshot moref=%s: %v", ref.Value, err)
	}
	defer c2.Close(ctx)
	disk, err := c2.OpenDiskLite(ctx, "")
	if err != nil {
		t.Fatalf("open at snapshot moref: %v", err)
	}
	defer disk.Close()
	buf := make([]byte, 4096)
	if _, err := disk.ReadAt(buf, 0); err != nil {
		t.Fatalf("read snapshot moref: %v", err)
	}
	t.Logf("snapshot moref %s path=%s size=%d", ref.Value, disk.Path(), disk.Size())
}
