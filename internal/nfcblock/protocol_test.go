package nfcblock

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"slices"
	"sync"
	"testing"
)

func nfcblockReply(w io.Writer, cmd, seq, paramSize uint32, params, extra []byte) error {
	hdr := make([]byte, 16)
	binary.LittleEndian.PutUint32(hdr[0:4], magic)
	binary.LittleEndian.PutUint32(hdr[4:8], cmd)
	binary.LittleEndian.PutUint32(hdr[8:12], paramSize)
	binary.LittleEndian.PutUint32(hdr[12:16], seq)
	block := make([]byte, paramSize)
	copy(block, params)
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	if _, err := w.Write(block); err != nil {
		return err
	}
	if len(extra) > 0 {
		if _, err := w.Write(extra); err != nil {
			return err
		}
	}
	return nil
}

type fakeDisk struct {
	mu     sync.Mutex
	data   []byte
	meta   map[string]string
	bitmap []byte
}

func serveFakeNfcblock(t *testing.T, conn net.Conn, disk *fakeDisk) {
	t.Helper()
	defer conn.Close()
	for {
		hdr := make([]byte, 16)
		if _, err := readFull(conn, hdr); err != nil {
			return
		}
		cmd := binary.LittleEndian.Uint32(hdr[4:8])
		psz := binary.LittleEndian.Uint32(hdr[8:12])
		seq := binary.LittleEndian.Uint32(hdr[12:16])
		params := make([]byte, psz)
		if _, err := readFull(conn, params); err != nil {
			return
		}
		switch cmd {
		case 0x02, 0x09, 0x03, 0x05:
			_ = nfcblockReply(conn, cmd, seq, 16, nil, nil)
		case 0x04:
			npath := binary.LittleEndian.Uint32(params[0:4])
			path := make([]byte, npath)
			if _, err := readFull(conn, path); err != nil {
				return
			}
			resp := make([]byte, 52)
			copy(resp[8:16], []byte{1, 2, 3, 4, 5, 6, 7, 8})
			binary.LittleEndian.PutUint32(resp[36:40], 512)
			binary.LittleEndian.PutUint32(resp[40:44], 1)
			binary.LittleEndian.PutUint32(resp[44:48], 1)
			binary.LittleEndian.PutUint32(resp[48:52], uint32(len(disk.data)/512))
			_ = nfcblockReply(conn, cmd, seq, 52, resp, nil)
		case 0x07:
			offset := int64(binary.LittleEndian.Uint64(params[16:24]))
			n := int(binary.LittleEndian.Uint32(params[32:36]))
			payload := make([]byte, n)
			disk.mu.Lock()
			if offset >= 0 && int(offset)+n <= len(disk.data) {
				copy(payload, disk.data[offset:int(offset)+n])
			}
			disk.mu.Unlock()
			_ = nfcblockReply(conn, 0x07, seq, 4, make([]byte, 4), payload)
		case 0x0B:
			klen := binary.LittleEndian.Uint32(params[8:12])
			key := make([]byte, klen)
			if _, err := readFull(conn, key); err != nil {
				return
			}
			val := disk.meta[string(key)]
			resp := make([]byte, 16)
			binary.LittleEndian.PutUint32(resp[12:16], uint32(len(val)))
			_ = nfcblockReply(conn, cmd, seq, 16, resp, []byte(val))
		case 0x0D:
			resp := make([]byte, 48)
			words := uint32((len(disk.bitmap) + 3) / 4)
			if words == 0 {
				words = 1
			}
			binary.LittleEndian.PutUint32(resp[44:48], words)
			bv := make([]byte, words*4)
			copy(bv, disk.bitmap)
			_ = nfcblockReply(conn, cmd, seq, 48, resp, bv)
		default:
			_ = nfcblockReply(conn, 0x01, seq, 16, nil, nil)
		}
	}
}

func TestSessionInitOpenReadClose(t *testing.T) {
	c1, c2 := net.Pipe()
	disk := &fakeDisk{
		data: bytes.Repeat([]byte{0xAB}, 4096),
		meta: map[string]string{"uuid": "abc"},
	}
	go serveFakeNfcblock(t, c2, disk)

	s := NewSession(c1)
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	open, err := s.Open("[ds] vm/disk.vmdk")
	if err != nil {
		t.Fatal(err)
	}
	if open.SectorSize != 512 {
		t.Fatalf("sector %d", open.SectorSize)
	}
	got, err := s.GetMetadata(open.Handle, "uuid")
	if err != nil {
		t.Fatal(err)
	}
	if got != "abc" {
		t.Fatalf("meta %q", got)
	}
	data, err := s.Read(open.Handle, 0, 16)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, bytes.Repeat([]byte{0xAB}, 16)) {
		t.Fatalf("read %x", data)
	}
	if err := s.CloseDisk(open.Handle); err != nil {
		t.Fatal(err)
	}
	if err := s.Disconnect(); err != nil {
		t.Fatal(err)
	}
}

func TestReadPipelineOutOfOrder(t *testing.T) {
	c1, c2 := net.Pipe()
	payload := make([]byte, 256)
	for i := range payload {
		payload[i] = byte(i)
	}
	type rec struct {
		seq uint32
		off int64
		n   int
	}
	go func() {
		defer c2.Close()
		var reads []rec
		for {
			hdr := make([]byte, 16)
			if _, err := readFull(c2, hdr); err != nil {
				return
			}
			cmd := binary.LittleEndian.Uint32(hdr[4:8])
			psz := binary.LittleEndian.Uint32(hdr[8:12])
			seq := binary.LittleEndian.Uint32(hdr[12:16])
			params := make([]byte, psz)
			if _, err := readFull(c2, params); err != nil {
				return
			}
			switch cmd {
			case 0x02, 0x09:
				_ = nfcblockReply(c2, cmd, seq, 16, nil, nil)
			case 0x04:
				npath := binary.LittleEndian.Uint32(params[0:4])
				_, _ = readFull(c2, make([]byte, npath))
				resp := make([]byte, 52)
				copy(resp[8:16], []byte{1, 2, 3, 4, 5, 6, 7, 8})
				binary.LittleEndian.PutUint32(resp[36:40], 512)
				_ = nfcblockReply(c2, cmd, seq, 52, resp, nil)
			case 0x07:
				reads = append(reads, rec{
					seq: seq,
					off: int64(binary.LittleEndian.Uint64(params[16:24])),
					n:   int(binary.LittleEndian.Uint32(params[32:36])),
				})
				if len(reads) == 3 {
					for i := 2; i >= 0; i-- {
						r := reads[i]
						buf := make([]byte, r.n)
						copy(buf, payload[r.off:int(r.off)+r.n])
						_ = nfcblockReply(c2, 0x07, r.seq, 4, make([]byte, 4), buf)
					}
					return
				}
			}
		}
	}()

	s := NewSession(c1)
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	open, err := s.Open("disk")
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.ReadPipeline(open.Handle, []ReadRequest{
		{Offset: 0, NBytes: 8},
		{Offset: 8, NBytes: 8},
		{Offset: 16, NBytes: 8},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out[0], payload[0:8]) || !bytes.Equal(out[1], payload[8:16]) || !bytes.Equal(out[2], payload[16:24]) {
		t.Fatalf("out-of-order mismatch: %x %x %x", out[0], out[1], out[2])
	}
}

func TestReadPipelineEmpty(t *testing.T) {
	s := NewSession(nil)
	out, err := s.ReadPipeline([8]byte{}, nil)
	if err != nil || out != nil {
		t.Fatalf("empty pipeline: %v %v", out, err)
	}
}

func TestRecvBadMagic(t *testing.T) {
	c1, c2 := net.Pipe()
	go func() {
		_, _ = c2.Write(make([]byte, 16))
		c2.Close()
	}()
	s := NewSession(c1)
	if _, err := s.recv(); err == nil {
		t.Fatal("expected bad magic")
	}
}

func TestQueryAllocatedBlocks(t *testing.T) {
	c1, c2 := net.Pipe()
	disk := &fakeDisk{data: make([]byte, 4096), bitmap: []byte{0x0B}}
	go serveFakeNfcblock(t, c2, disk)
	s := NewSession(c1)
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	open, err := s.Open("disk")
	if err != nil {
		t.Fatal(err)
	}
	bv, err := s.QueryAllocatedBlocks(open.Handle, 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(bv) == 0 || bv[0] != 0x0B {
		t.Fatalf("bitmap %x", bv)
	}
}

func TestRecvOrError(t *testing.T) {
	c1, c2 := net.Pipe()
	go func() {
		msg := []byte("boom")
		params := make([]byte, 16)
		binary.LittleEndian.PutUint32(params[0:4], 5)
		binary.LittleEndian.PutUint32(params[12:16], uint32(len(msg)))
		_ = nfcblockReply(c2, 0x01, 0, 16, params, msg)
		c2.Close()
	}()
	s := NewSession(c1)
	_, err := s.recvOrError()
	if err == nil {
		t.Fatal("expected NFC block error")
	}
}

func TestGetMetadataError(t *testing.T) {
	c1, c2 := net.Pipe()
	t.Cleanup(func() { c1.Close(); c2.Close() })
	go func() {
		hdr := make([]byte, 16)
		if _, err := readFull(c2, hdr); err != nil {
			return
		}
		psz := binary.LittleEndian.Uint32(hdr[8:12])
		params := make([]byte, psz)
		if _, err := readFull(c2, params); err != nil {
			return
		}
		klen := binary.LittleEndian.Uint32(params[8:12])
		_, _ = readFull(c2, make([]byte, klen))
		msg := []byte("no such key")
		errParams := make([]byte, 16)
		binary.LittleEndian.PutUint32(errParams[0:4], 7)
		binary.LittleEndian.PutUint32(errParams[12:16], uint32(len(msg)))
		_ = nfcblockReply(c2, 0x01, binary.LittleEndian.Uint32(hdr[12:16]), 16, errParams, msg)
	}()
	if _, err := NewSession(c1).GetMetadata([8]byte{1}, "uuid"); err == nil {
		t.Fatal("error packet must not be parsed as a metadata value")
	}
}

func TestSendParamsTooLarge(t *testing.T) {
	s := NewSession(&net.TCPConn{})
	if err := s.send(1, 4, make([]byte, 8), nil); err == nil {
		t.Fatal("expected params too large")
	}
}

func TestOpenDefaultSectorSize(t *testing.T) {
	c1, c2 := net.Pipe()
	go func() {
		hdr := make([]byte, 16)
		_, _ = readFull(c2, hdr)
		psz := binary.LittleEndian.Uint32(hdr[8:12])
		params := make([]byte, psz)
		_, _ = readFull(c2, params)
		npath := binary.LittleEndian.Uint32(params[0:4])
		_, _ = readFull(c2, make([]byte, npath))
		resp := make([]byte, 52)
		copy(resp[8:16], []byte{9, 9, 9, 9, 9, 9, 9, 9})
		_ = nfcblockReply(c2, 0x04, binary.LittleEndian.Uint32(hdr[12:16]), 52, resp, nil)
		c2.Close()
	}()
	open, err := NewSession(c1).Open("x")
	if err != nil {
		t.Fatal(err)
	}
	if open.SectorSize != 512 {
		t.Fatalf("default sector %d", open.SectorSize)
	}
}

func TestInitErrorPacket(t *testing.T) {
	c1, c2 := net.Pipe()
	t.Cleanup(func() { c1.Close(); c2.Close() })
	go func() {
		hdr := make([]byte, 16)
		if _, err := readFull(c2, hdr); err != nil {
			return
		}
		psz := binary.LittleEndian.Uint32(hdr[8:12])
		_, _ = readFull(c2, make([]byte, psz))
		msg := []byte("init failed")
		params := make([]byte, 16)
		binary.LittleEndian.PutUint32(params[0:4], 1)
		binary.LittleEndian.PutUint32(params[12:16], uint32(len(msg)))
		_ = nfcblockReply(c2, 0x01, binary.LittleEndian.Uint32(hdr[12:16]), 16, params, msg)
	}()
	if err := NewSession(c1).Init(); err == nil {
		t.Fatal("Init must surface NFC block error packets")
	}
}

func TestReadPipelineUnexpectedSeq(t *testing.T) {
	c1, c2 := net.Pipe()
	t.Cleanup(func() { c1.Close(); c2.Close() })
	go func() {
		hdr := make([]byte, 16)
		if _, err := readFull(c2, hdr); err != nil {
			return
		}
		psz := binary.LittleEndian.Uint32(hdr[8:12])
		_, _ = readFull(c2, make([]byte, psz))
		_ = nfcblockReply(c2, 0x07, 99, 4, make([]byte, 4), []byte("xxxx"))
	}()
	s := NewSession(c1)
	if _, err := s.ReadPipeline([8]byte{1}, []ReadRequest{{Offset: 0, NBytes: 4}}); err == nil {
		t.Fatal("unexpected seq must fail")
	}
}

func TestOpenFailedStatus(t *testing.T) {
	c1, c2 := net.Pipe()
	t.Cleanup(func() { c1.Close(); c2.Close() })
	go func() {
		hdr := make([]byte, 16)
		if _, err := readFull(c2, hdr); err != nil {
			return
		}
		psz := binary.LittleEndian.Uint32(hdr[8:12])
		params := make([]byte, psz)
		_, _ = readFull(c2, params)
		npath := binary.LittleEndian.Uint32(params[0:4])
		_, _ = readFull(c2, make([]byte, npath))
		resp := make([]byte, 52)
		binary.LittleEndian.PutUint32(resp[0:4], 1)
		_ = nfcblockReply(c2, 0x04, binary.LittleEndian.Uint32(hdr[12:16]), 52, resp, nil)
	}()
	if _, err := NewSession(c1).Open("x"); err == nil {
		t.Fatal("nonzero open status must fail")
	}
}

func TestClipExtents(t *testing.T) {
	const gib = 1 << 30
	extents := []AllocatedExtent{
		{Offset: 0, Length: 100, Type: 0},
		{Offset: 100, Length: 50, Type: 3},
		{Offset: 150, Length: 6 * gib, Type: 0},
	}
	tests := []struct {
		name          string
		offset, count uint64
		want          []AllocatedExtent
	}{
		{"whole disk", 0, 150 + 6*gib, extents},
		{"inside one extent", 10, 20, []AllocatedExtent{{Offset: 10, Length: 20, Type: 0}}},
		{"across a boundary", 90, 20, []AllocatedExtent{{Offset: 90, Length: 10, Type: 0}, {Offset: 100, Length: 10, Type: 3}}},
		{"exactly one extent", 100, 50, extents[1:2]},
		{"part of an extent over 4 GiB", 150, 4*gib - 512, []AllocatedExtent{{Offset: 150, Length: 4*gib - 512, Type: 0}}},
		{"past the end", 150 + 6*gib, 512, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClipExtents(extents, tc.offset, tc.count); !slices.Equal(got, tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
