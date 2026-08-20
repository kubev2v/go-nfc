package nfc

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kubev2v/go-nfc/internal/authd"
	"github.com/kubev2v/go-nfc/internal/nfcblock"
)

const fakeMagic uint32 = 0xA100DA7A

func writeFake(w io.Writer, cmd, seq, psz uint32, params, extra []byte) {
	hdr := make([]byte, 16)
	binary.LittleEndian.PutUint32(hdr[0:4], fakeMagic)
	binary.LittleEndian.PutUint32(hdr[4:8], cmd)
	binary.LittleEndian.PutUint32(hdr[8:12], psz)
	binary.LittleEndian.PutUint32(hdr[12:16], seq)
	block := make([]byte, psz)
	copy(block, params)
	_, _ = w.Write(hdr)
	_, _ = w.Write(block)
	if len(extra) > 0 {
		_, _ = w.Write(extra)
	}
}

func serveNfcFake(conn net.Conn, payload, bitmap []byte) {
	serveNfcFakeOnRead(conn, payload, bitmap, nil)
}

func serveNfcFakeOnRead(conn net.Conn, payload, bitmap []byte, onRead func()) {
	defer conn.Close()
	for {
		hdr := make([]byte, 16)
		if _, err := io.ReadFull(conn, hdr); err != nil {
			return
		}
		cmd := binary.LittleEndian.Uint32(hdr[4:8])
		psz := binary.LittleEndian.Uint32(hdr[8:12])
		seq := binary.LittleEndian.Uint32(hdr[12:16])
		params := make([]byte, psz)
		if _, err := io.ReadFull(conn, params); err != nil {
			return
		}
		switch cmd {
		case 0x02, 0x09, 0x03, 0x05:
			writeFake(conn, cmd, seq, 16, nil, nil)
		case 0x04:
			npath := binary.LittleEndian.Uint32(params[0:4])
			_, _ = io.ReadFull(conn, make([]byte, npath))
			resp := make([]byte, 52)
			copy(resp[8:16], []byte{1, 2, 3, 4, 5, 6, 7, 8})
			binary.LittleEndian.PutUint32(resp[36:40], 512)
			writeFake(conn, cmd, seq, 52, resp, nil)
		case 0x07:
			if onRead != nil {
				onRead()
			}
			off := int64(binary.LittleEndian.Uint64(params[16:24]))
			n := int(binary.LittleEndian.Uint32(params[32:36]))
			// ESXi NFC block rejects unaligned reads (error 0x13).
			if off%512 != 0 || n%512 != 0 || n <= 0 {
				msg := []byte("DiskLib: One of the parameters supplied is invalid")
				errp := make([]byte, 16)
				binary.LittleEndian.PutUint32(errp[0:4], 0x13)
				binary.LittleEndian.PutUint32(errp[12:16], uint32(len(msg)))
				writeFake(conn, 0x01, seq, 16, errp, msg)
				continue
			}
			data := make([]byte, n)
			if off >= 0 && int(off)+n <= len(payload) {
				copy(data, payload[off:int(off)+n])
			}
			writeFake(conn, 0x07, seq, 4, make([]byte, 4), data)
		case 0x0D:
			resp := make([]byte, 48)
			words := uint32((len(bitmap) + 3) / 4)
			if words == 0 {
				words = 1
			}
			binary.LittleEndian.PutUint32(resp[44:48], words)
			bv := make([]byte, words*4)
			copy(bv, bitmap)
			writeFake(conn, cmd, seq, 48, resp, bv)
		default:
			writeFake(conn, 0x01, seq, 16, nil, nil)
		}
	}
}

func TestParseVMExtra(t *testing.T) {
	name, uuid, moref := ParseVM("  moref=vm-184  ")
	if name != "" || uuid != "" || moref != "vm-184" {
		t.Fatalf("%q %q %q", name, uuid, moref)
	}
	name, uuid, moref = ParseVM("uuid=not-enough-hyphens")
	if uuid != "not-enough-hyphens" || name != "" {
		t.Fatalf("explicit uuid prefix: %q %q", name, uuid)
	}
}

func TestDiskMetadataCopyAndClose(t *testing.T) {
	d := &Disk{
		client:   &Client{},
		metadata: map[string]string{"uuid": "x"},
		closed:   true,
	}
	meta := d.Metadata()
	meta["uuid"] = "mutated"
	if d.Metadata()["uuid"] != "x" {
		t.Fatal("metadata map must be copied")
	}
	if _, err := d.ReadAt(make([]byte, 1), 0); err == nil {
		t.Fatal("expected closed")
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := d.QueryAllocatedBlocks(); err == nil {
		t.Fatal("expected closed query")
	}
}

func TestReadAtRange(t *testing.T) {
	d := &Disk{client: &Client{pipelineDepth: 1}, size: 100}
	if _, err := d.ReadAt(make([]byte, 1), -1); err == nil {
		t.Fatal("negative offset")
	}
	if _, err := d.ReadAt(make([]byte, 1), 100); err == nil {
		t.Fatal("offset at size")
	}
}

func startFakeSession(t *testing.T, payload []byte, bitmap []byte) (*nfcblock.Session, [8]byte) {
	t.Helper()
	sess, handle, _ := startFakeSessionOnRead(t, payload, bitmap, nil)
	return sess, handle
}

func startFakeSessionOnRead(t *testing.T, payload []byte, bitmap []byte, onRead func()) (*nfcblock.Session, [8]byte, net.Conn) {
	t.Helper()
	// TCP, not net.Pipe: ReadPipeline writes several requests before reading
	// replies, and an unbuffered pipe deadlocks on the reverse path.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		serveNfcFakeOnRead(c, payload, bitmap, onRead)
	}()
	c1, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c1.Close() })
	s := nfcblock.NewSession(c1)
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	open, err := s.Open("disk")
	if err != nil {
		t.Fatal(err)
	}
	return s, open.Handle, c1
}

func waitErr(t *testing.T, ch <-chan error, d time.Duration, what string) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(d):
		t.Fatalf("%s timed out after %s", what, d)
		return nil
	}
}

func TestReadAtPipelineChunks(t *testing.T) {
	payload := make([]byte, 256*1024)
	for i := range payload {
		payload[i] = byte(i)
	}
	sess, handle := startFakeSession(t, payload, nil)
	d := &Disk{
		client:     &Client{nfcblock: sess, pipelineDepth: 2},
		handle:     handle,
		size:       int64(len(payload)),
		sectorSize: 512,
	}
	buf := make([]byte, 140000)
	n, err := d.ReadAt(buf, 100)
	if err != nil {
		t.Fatal(err)
	}
	if n != 140000 {
		t.Fatalf("n=%d", n)
	}
	if !bytes.Equal(buf, payload[100:100+140000]) {
		t.Fatal("chunked read mismatch")
	}

	tail := make([]byte, 50)
	n, err = d.ReadAt(tail, int64(len(payload)-20))
	if err != nil {
		t.Fatal(err)
	}
	if n != 20 {
		t.Fatalf("eof clamp n=%d", n)
	}
}

func TestQueryAllocatedBlocksExtents(t *testing.T) {
	const chunk = 128 * 512
	payload := make([]byte, chunk*4)
	sess, handle := startFakeSession(t, payload, []byte{0x0B}) // bits 0,1,3
	d := &Disk{
		client:     &Client{nfcblock: sess, pipelineDepth: 1},
		handle:     handle,
		size:       int64(len(payload)),
		sectorSize: 512,
	}
	ext, err := d.QueryAllocatedBlocks()
	if err != nil {
		t.Fatal(err)
	}
	if len(ext) != 3 {
		t.Fatalf("extents %d: %+v", len(ext), ext)
	}
	if ext[0].Type != 0 || ext[0].Length != chunk*2 {
		t.Fatalf("first %+v", ext[0])
	}
	if ext[1].Type != 3 || ext[1].Length != chunk {
		t.Fatalf("hole %+v", ext[1])
	}
	if ext[2].Type != 0 || ext[2].Offset != uint64(chunk*3) {
		t.Fatalf("last %+v", ext[2])
	}
	assertExtentsCover(t, ext, d.size)
}

func TestConnectDefaultPort(t *testing.T) {
	ctx := context.Background()
	_, err := Connect(ctx, Config{Server: "127.0.0.1:1", User: "u", Password: "p", VMName: "vm"})
	if err == nil {
		t.Fatal("expected connect failure")
	}
}

func assertExtentsCover(t *testing.T, ext []nfcblock.AllocatedExtent, size int64) {
	t.Helper()
	if size <= 0 {
		return
	}
	if len(ext) == 0 {
		t.Fatal("nbdkit extents must include at least one range")
	}
	if ext[0].Offset != 0 {
		t.Fatalf("first extent must start at 0, got %+v", ext[0])
	}
	var pos uint64
	for i, e := range ext {
		if e.Offset != pos {
			t.Fatalf("gap before extent %d: %+v (pos=%d)", i, e, pos)
		}
		if e.Length == 0 {
			t.Fatalf("zero-length extent %d", i)
		}
		if e.Type != 0 && e.Type != 3 {
			t.Fatalf("extent type %d (want 0 allocated or 3 hole|zero)", e.Type)
		}
		pos += e.Length
	}
	if pos != uint64(size) {
		t.Fatalf("extents cover %d bytes, disk is %d (tail dropped?)", pos, size)
	}
}

func TestQueryAllocatedBlocksCoversTail(t *testing.T) {
	const chunk = 128 * 512
	payload := make([]byte, chunk+512) // one full 64KiB chunk plus a partial tail
	sess, handle := startFakeSession(t, payload, []byte{0x01})
	d := &Disk{
		client:     &Client{nfcblock: sess, pipelineDepth: 1},
		handle:     handle,
		size:       int64(len(payload)),
		sectorSize: 512,
	}
	ext, err := d.QueryAllocatedBlocks()
	if err != nil {
		t.Fatal(err)
	}
	assertExtentsCover(t, ext, d.size)
}

func TestQueryAllocatedBlocksSmallDisk(t *testing.T) {
	d := &Disk{client: &Client{}, size: 4096, sectorSize: 512}
	ext, err := d.QueryAllocatedBlocks()
	if err != nil {
		t.Fatal(err)
	}
	assertExtentsCover(t, ext, d.size)
	if ext[0].Type != 0 {
		t.Fatal("unknown small-disk bitmap must be treated as allocated, not a hole")
	}
}

func TestReadAtEmptyAndUnaligned(t *testing.T) {
	payload := make([]byte, 65536+512)
	for i := range payload {
		payload[i] = byte(i)
	}
	sess, handle := startFakeSession(t, payload, nil)
	d := &Disk{
		client:     &Client{nfcblock: sess, pipelineDepth: 0}, // 0 must not hang
		handle:     handle,
		size:       int64(len(payload)),
		sectorSize: 512,
	}
	n, err := d.ReadAt(nil, 0)
	if err != nil || n != 0 {
		t.Fatalf("empty read: n=%d err=%v", n, err)
	}
	buf := make([]byte, 65536+50)
	n, err = d.ReadAt(buf, 10)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(buf) {
		t.Fatalf("n=%d", n)
	}
	if !bytes.Equal(buf, payload[10:10+len(buf)]) {
		t.Fatal("unaligned 64KiB+ read mismatch")
	}

	tail := make([]byte, 50)
	n, err = d.ReadAt(tail, int64(len(payload)-20))
	if err != nil {
		t.Fatal(err)
	}
	if n != 20 {
		t.Fatalf("unaligned eof clamp n=%d", n)
	}
	if !bytes.Equal(tail[:20], payload[len(payload)-20:]) {
		t.Fatal("unaligned tail mismatch")
	}
}

func TestQueryAllocatedBlocksHoleThenTail(t *testing.T) {
	const chunk = 128 * 512
	payload := make([]byte, chunk+1024)
	sess, handle := startFakeSession(t, payload, []byte{0x00}) // first chunk a hole
	d := &Disk{
		client:     &Client{nfcblock: sess, pipelineDepth: 1},
		handle:     handle,
		size:       int64(len(payload)),
		sectorSize: 512,
	}
	ext, err := d.QueryAllocatedBlocks()
	if err != nil {
		t.Fatal(err)
	}
	assertExtentsCover(t, ext, d.size)
	if len(ext) < 2 {
		t.Fatalf("want hole then allocated tail, got %+v", ext)
	}
	if ext[0].Type != 3 || ext[len(ext)-1].Type != 0 {
		t.Fatalf("tail remnant must be allocated, got %+v", ext)
	}
}

func TestConnectCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Connect(ctx, Config{Server: "127.0.0.1:1", User: "u", Password: "p", VMName: "vm"})
		done <- err
	}()
	err := waitErr(t, done, 10*time.Second, "Connect with canceled context")
	if err == nil {
		t.Fatal("expected connect error")
	}
	if !errors.Is(err, context.Canceled) && !strings.Contains(err.Error(), "canceled") && !strings.Contains(err.Error(), "refused") {
		t.Logf("canceled connect error (still failed, not context.Canceled): %v", err)
	}
}

func TestConnectDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Connect(ctx, Config{Server: "192.0.2.1", User: "u", Password: "p", VMName: "vm"})
		done <- err
	}()
	err := waitErr(t, done, 5*time.Second, "Connect with 200ms deadline")
	if err == nil {
		t.Fatal("expected deadline connect error")
	}
}

func TestDiskCloseWaitsForReadAt(t *testing.T) {
	payload := bytes.Repeat([]byte{0xAB}, 512)
	started := make(chan struct{})
	sess, handle, _ := startFakeSessionOnRead(t, payload, nil, func() {
		close(started)
		time.Sleep(80 * time.Millisecond)
	})
	d := &Disk{
		client:     &Client{nfcblock: sess, pipelineDepth: 1},
		handle:     handle,
		size:       int64(len(payload)),
		sectorSize: 512,
	}

	readDone := make(chan error, 1)
	go func() {
		n, err := d.ReadAt(make([]byte, 512), 0)
		if err == nil && n != 512 {
			readDone <- fmt.Errorf("n=%d", n)
			return
		}
		readDone <- err
	}()
	<-started

	closeDone := make(chan error, 1)
	go func() { closeDone <- d.Close() }()
	select {
	case err := <-closeDone:
		t.Fatalf("Disk.Close returned while ReadAt held the mutex: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	if err := waitErr(t, readDone, 5*time.Second, "ReadAt"); err != nil {
		t.Fatalf("ReadAt: %v", err)
	}
	if err := waitErr(t, closeDone, 5*time.Second, "Disk.Close"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := d.ReadAt(make([]byte, 512), 0); err == nil {
		t.Fatal("ReadAt after Close must fail")
	}
}

func TestReadAtUnblockedWhenConnClosed(t *testing.T) {
	payload := bytes.Repeat([]byte{0xCD}, 512)
	started := make(chan struct{})
	block := make(chan struct{})
	sess, handle, conn := startFakeSessionOnRead(t, payload, nil, func() {
		close(started)
		<-block
	})
	d := &Disk{
		client:     &Client{nfcblock: sess, pipelineDepth: 1},
		handle:     handle,
		size:       int64(len(payload)),
		sectorSize: 512,
	}

	readDone := make(chan error, 1)
	go func() {
		_, err := d.ReadAt(make([]byte, 512), 0)
		readDone <- err
	}()
	<-started
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	close(block)
	err := waitErr(t, readDone, 5*time.Second, "ReadAt after peer close")
	if err == nil {
		t.Fatal("ReadAt must fail after the NFC socket is closed")
	}
}

func TestClientCloseDuringReadAt(t *testing.T) {
	payload := bytes.Repeat([]byte{0xEF}, 512)
	started := make(chan struct{})
	sess, handle, tcp := startFakeSessionOnRead(t, payload, nil, func() {
		close(started)
		time.Sleep(150 * time.Millisecond)
	})
	ac := &authd.Conn{}
	ac.Conn = tcp
	client := &Client{nfcblock: sess, conn: ac, pipelineDepth: 1}
	d := &Disk{
		client:     client,
		handle:     handle,
		size:       int64(len(payload)),
		sectorSize: 512,
	}

	readDone := make(chan error, 1)
	go func() {
		_, err := d.ReadAt(make([]byte, 512), 0)
		readDone <- err
	}()
	<-started

	closeDone := make(chan error, 1)
	go func() { closeDone <- client.Close(context.Background()) }()

	_ = waitErr(t, readDone, 5*time.Second, "ReadAt during Client.Close")
	_ = waitErr(t, closeDone, 5*time.Second, "Client.Close during ReadAt")
	if _, err := d.ReadAt(make([]byte, 512), 0); err == nil {
		t.Fatal("ReadAt after Client.Close must fail")
	}
}

func TestConcurrentDiskCloseAndReadAt(t *testing.T) {
	payload := bytes.Repeat([]byte{0x11}, 512)
	sess, handle := startFakeSession(t, payload, nil)
	d := &Disk{
		client:     &Client{nfcblock: sess, pipelineDepth: 1},
		handle:     handle,
		size:       int64(len(payload)),
		sectorSize: 512,
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = d.ReadAt(make([]byte, 512), 0)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = d.Close()
	}()
	wg.Wait()
	if _, err := d.ReadAt(make([]byte, 512), 0); err == nil {
		t.Fatal("ReadAt after concurrent Close must fail")
	}
}
