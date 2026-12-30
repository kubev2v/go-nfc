package nfcblock

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sort"
	"sync"
	"time"
)

const magic uint32 = 0xA100DA7A

// Session implements the NFC block protocol over a connection.
//
// Two read paths coexist:
//
//   - Synchronous request/response (Init, Open, GetMetadata, QueryAllocatedBlocks,
//     CloseDisk, Disconnect, Read, ReadPipeline). Used single-threaded during setup
//     and teardown, or by callers that never start the async reader.
//   - An async reader goroutine (started lazily by ReadChunks/submitRead) that
//     decouples send from receive so a *single* connection can carry many
//     concurrent reads with a continuously full pipeline — the key to saturating
//     one high-latency TCP stream. Responses are matched to waiters by sequence
//     number and the payload is read zero-copy into the caller's buffer.
//
// The two paths never run at once: the synchronous teardown/query methods call
// StopReader first, which pauses the reader at a message boundary (safe because
// callers hold an exclusive lock that excludes in-flight async reads). The next
// ReadChunks transparently restarts it.
type Session struct {
	conn net.Conn

	// sendMu serializes frame writes and guards seq.
	sendMu sync.Mutex
	seq    uint32

	// mu guards the reader state below.
	mu         sync.Mutex
	waiters    map[uint32]*readWaiter
	running    bool
	stopReq    bool
	broken     error
	readerDone chan struct{}
}

// readWaiter is one outstanding async read. The reader goroutine writes the
// payload directly into buf and then signals done.
type readWaiter struct {
	buf  []byte
	done chan error
}

// NewSession wraps a connection after authd/NFC handshake.
func NewSession(conn net.Conn) *Session {
	return &Session{conn: conn}
}

// Init performs NFC block initialization commands.
func (s *Session) Init() error {
	initParams := make([]byte, 16)
	binary.LittleEndian.PutUint32(initParams[0:4], 1)
	binary.LittleEndian.PutUint32(initParams[12:16], 4)
	if err := s.send(0x02, 16, initParams, nil); err != nil {
		return err
	}
	if _, err := s.recvOrError(); err != nil {
		return err
	}
	if err := s.send(0x09, 12, nil, nil); err != nil {
		return err
	}
	if _, err := s.recvOrError(); err != nil {
		return err
	}
	return nil
}

// OpenResult holds disk open response fields.
type OpenResult struct {
	Handle     [8]byte
	SectorSize uint32
	Cylinders  uint32
	Heads      uint32
	Sectors    uint32
}

// Open opens a VMDK by datastore path (read-only).
func (s *Session) Open(path string) (*OpenResult, error) {
	pathBytes := []byte(path)
	params := make([]byte, 60)
	binary.LittleEndian.PutUint32(params[0:4], uint32(len(pathBytes)))
	binary.LittleEndian.PutUint32(params[16:20], 4)    // read-only
	binary.LittleEndian.PutUint32(params[20:24], 0x1E) // flags

	if err := s.send(0x04, 60, params, pathBytes); err != nil {
		return nil, err
	}
	resp, err := s.recvOrError()
	if err != nil {
		return nil, err
	}
	if binary.LittleEndian.Uint32(resp[0:4]) != 0 {
		return nil, fmt.Errorf("open failed status=0x%x", binary.LittleEndian.Uint32(resp[0:4]))
	}

	result := &OpenResult{}
	copy(result.Handle[:], resp[8:16])
	result.SectorSize = binary.LittleEndian.Uint32(resp[36:40])
	if result.SectorSize == 0 {
		result.SectorSize = 512
	}
	result.Cylinders = binary.LittleEndian.Uint32(resp[40:44])
	result.Heads = binary.LittleEndian.Uint32(resp[44:48])
	result.Sectors = binary.LittleEndian.Uint32(resp[48:52])
	return result, nil
}

// GetMetadata reads a metadata key value.
func (s *Session) GetMetadata(handle [8]byte, key string) (string, error) {
	keyBytes := []byte(key)
	params := make([]byte, 16)
	copy(params[0:8], handle[:])
	binary.LittleEndian.PutUint32(params[8:12], uint32(len(keyBytes)))

	if err := s.send(0x0B, 16, params, keyBytes); err != nil {
		return "", err
	}
	resp, err := s.recvOrError()
	if err != nil {
		return "", err
	}
	vlen := binary.LittleEndian.Uint32(resp[12:16])
	if vlen == 0 {
		return "", nil
	}
	val := make([]byte, vlen)
	if _, err := readFull(s.conn, val); err != nil {
		return "", err
	}
	return string(val), nil
}

// ReadRequest is one NFC block read in a pipeline batch.
type ReadRequest struct {
	Offset int64
	NBytes int
}

func (s *Session) sendRead(handle [8]byte, offset int64, nbytes int) error {
	params := make([]byte, 44)
	copy(params[0:8], handle[:])
	binary.LittleEndian.PutUint64(params[8:16], 1)
	binary.LittleEndian.PutUint64(params[16:24], uint64(offset))
	binary.LittleEndian.PutUint64(params[24:32], uint64(nbytes))
	binary.LittleEndian.PutUint32(params[32:36], uint32(nbytes))
	binary.LittleEndian.PutUint32(params[36:40], uint32(nbytes))
	return s.send(0x07, 44, params, nil)
}

func (s *Session) recvRead(offset int64, nbytes int) ([]byte, error) {
	resp, err := s.recvOrError()
	if err != nil {
		return nil, err
	}
	if binary.LittleEndian.Uint32(resp[0:4]) != 0 {
		return nil, fmt.Errorf("read error at %d: status=0x%x", offset, binary.LittleEndian.Uint32(resp[0:4]))
	}
	data := make([]byte, nbytes)
	if _, err := readFull(s.conn, data); err != nil {
		return nil, err
	}
	return data, nil
}

// Read reads nbytes at byte offset from disk.
func (s *Session) Read(handle [8]byte, offset int64, nbytes int) ([]byte, error) {
	if err := s.sendRead(handle, offset, nbytes); err != nil {
		return nil, err
	}
	return s.recvRead(offset, nbytes)
}

// ReadPipeline issues multiple reads on one connection before waiting for responses.
// Responses are matched by sequence number, not arrival order.
func (s *Session) ReadPipeline(handle [8]byte, reqs []ReadRequest) ([][]byte, error) {
	if len(reqs) == 0 {
		return nil, nil
	}

	// Record the seq number for each request.
	startSeq := s.seq
	for _, req := range reqs {
		if err := s.sendRead(handle, req.Offset, req.NBytes); err != nil {
			return nil, err
		}
	}

	// Build a map from seq number to request index.
	seqToIdx := make(map[uint32]int, len(reqs))
	for i := range reqs {
		seqToIdx[startSeq+uint32(i)] = i
	}

	out := make([][]byte, len(reqs))
	for range reqs {
		// Read the response header to get the seq number.
		hdr := make([]byte, 16)
		if _, err := readFull(s.conn, hdr); err != nil {
			return nil, err
		}
		m := binary.LittleEndian.Uint32(hdr[0:4])
		if m != magic {
			return nil, fmt.Errorf("bad magic 0x%08x", m)
		}
		cmd := binary.LittleEndian.Uint32(hdr[4:8])
		psz := binary.LittleEndian.Uint32(hdr[8:12])
		respSeq := binary.LittleEndian.Uint32(hdr[12:16])

		params := make([]byte, psz)
		if _, err := readFull(s.conn, params); err != nil {
			return nil, err
		}

		if cmd == 0x01 {
			ecode := binary.LittleEndian.Uint32(params[0:4])
			msglen := binary.LittleEndian.Uint32(params[12:16])
			msg := ""
			if msglen > 0 && msglen < 10000 {
				buf := make([]byte, msglen)
				if _, err := readFull(s.conn, buf); err == nil {
					msg = string(buf)
				}
			}
			return nil, fmt.Errorf("NFC block error 0x%x: %s", ecode, msg)
		}

		idx, ok := seqToIdx[respSeq]
		if !ok {
			return nil, fmt.Errorf("unexpected response seq %d", respSeq)
		}

		if binary.LittleEndian.Uint32(params[0:4]) != 0 {
			return nil, fmt.Errorf("read error at seq %d: status=0x%x",
				respSeq, binary.LittleEndian.Uint32(params[0:4]))
		}

		data := make([]byte, reqs[idx].NBytes)
		if _, err := readFull(s.conn, data); err != nil {
			return nil, err
		}
		out[idx] = data
	}
	return out, nil
}

// AllocatedExtent describes one allocated/hole region.
type AllocatedExtent struct {
	Offset uint64
	Length uint64
	Type   uint32 // 0 = allocated, 3 = hole|zero
}

// ClipExtents returns the parts of extents inside [offset, offset+count).
// extents must be sorted by offset and must not overlap.
func ClipExtents(extents []AllocatedExtent, offset, count uint64) []AllocatedExtent {
	end := offset + count
	first := sort.Search(len(extents), func(i int) bool {
		return extents[i].Offset+extents[i].Length > offset
	})
	var out []AllocatedExtent
	for _, e := range extents[first:] {
		if e.Offset >= end {
			break
		}
		start := max(e.Offset, offset)
		stop := min(e.Offset+e.Length, end)
		out = append(out, AllocatedExtent{Offset: start, Length: stop - start, Type: e.Type})
	}
	return out
}

// QueryAllocatedBlocks queries the allocation map for the entire disk.
// chunkSize is in sectors (typically 128 = 64KiB).
// Returns a bit vector where set bits indicate allocated chunks.
func (s *Session) QueryAllocatedBlocks(handle [8]byte, numChunks int) ([]byte, error) {
	s.StopReader() // this call reads the conn synchronously; the async reader must not race it
	params := make([]byte, 48)
	copy(params[0:8], handle[:])
	binary.LittleEndian.PutUint64(params[8:16], 0)      // startSector
	binary.LittleEndian.PutUint64(params[16:24], 65536) // maxSectors (ignored by server?)
	binary.LittleEndian.PutUint64(params[24:32], 0)     // reserved
	binary.LittleEndian.PutUint64(params[32:40], uint64(numChunks))
	binary.LittleEndian.PutUint64(params[40:48], 0) // reserved

	if err := s.send(0x0D, 48, params, nil); err != nil {
		return nil, err
	}
	resp, err := s.recvOrError()
	if err != nil {
		return nil, err
	}

	bvWords := binary.LittleEndian.Uint32(resp[44:48])
	if bvWords == 0 {
		return nil, nil
	}
	bv := make([]byte, bvWords*4)
	if _, err := readFull(s.conn, bv); err != nil {
		return nil, err
	}
	return bv, nil
}

// CloseDisk closes an open disk handle.
func (s *Session) CloseDisk(handle [8]byte) error {
	s.StopReader()
	params := make([]byte, 8)
	copy(params, handle[:])
	if err := s.send(0x05, 8, params, nil); err != nil {
		return err
	}
	_, err := s.recvOrError()
	return err
}

// Disconnect ends the NFC block session.
func (s *Session) Disconnect() error {
	s.StopReader()
	if err := s.send(0x03, 4, nil, nil); err != nil {
		return err
	}
	_, err := s.recvOrError()
	return err
}

func (s *Session) send(cmd, paramSize uint32, params, vardata []byte) error {
	if len(params) > int(paramSize) {
		return fmt.Errorf("params too large")
	}
	s.sendMu.Lock()
	defer s.sendMu.Unlock()

	hdr := make([]byte, 16)
	binary.LittleEndian.PutUint32(hdr[0:4], magic)
	binary.LittleEndian.PutUint32(hdr[4:8], cmd)
	binary.LittleEndian.PutUint32(hdr[8:12], paramSize)
	binary.LittleEndian.PutUint32(hdr[12:16], s.seq)
	s.seq++

	paramBlock := make([]byte, paramSize)
	copy(paramBlock, params)

	if _, err := s.conn.Write(hdr); err != nil {
		return err
	}
	if _, err := s.conn.Write(paramBlock); err != nil {
		return err
	}
	if len(vardata) > 0 {
		if _, err := s.conn.Write(vardata); err != nil {
			return err
		}
	}
	return nil
}

// submitRead registers a waiter and sends one 0x07 read request in a single
// write. The async reader goroutine (started here on first use) delivers the
// payload into dst and signals the returned waiter. Safe for concurrent callers.
func (s *Session) submitRead(handle [8]byte, offset int64, dst []byte) (*readWaiter, error) {
	w := &readWaiter{buf: dst, done: make(chan error, 1)}

	s.sendMu.Lock()
	s.mu.Lock()
	if s.broken != nil {
		err := s.broken
		s.mu.Unlock()
		s.sendMu.Unlock()
		return nil, err
	}
	s.ensureReaderLocked()
	if s.waiters == nil {
		s.waiters = make(map[uint32]*readWaiter)
	}
	seq := s.seq
	s.seq++
	s.waiters[seq] = w
	s.mu.Unlock()

	nbytes := len(dst)
	frame := make([]byte, 16+44)
	binary.LittleEndian.PutUint32(frame[0:4], magic)
	binary.LittleEndian.PutUint32(frame[4:8], 0x07)
	binary.LittleEndian.PutUint32(frame[8:12], 44)
	binary.LittleEndian.PutUint32(frame[12:16], seq)
	p := frame[16:]
	copy(p[0:8], handle[:])
	binary.LittleEndian.PutUint64(p[8:16], 1)
	binary.LittleEndian.PutUint64(p[16:24], uint64(offset))
	binary.LittleEndian.PutUint64(p[24:32], uint64(nbytes))
	binary.LittleEndian.PutUint32(p[32:36], uint32(nbytes))
	binary.LittleEndian.PutUint32(p[36:40], uint32(nbytes))
	_, werr := s.conn.Write(frame)
	s.sendMu.Unlock()

	if werr != nil {
		s.mu.Lock()
		delete(s.waiters, seq)
		s.mu.Unlock()
		return nil, werr
	}
	return w, nil
}

// ReadChunks issues all reqs concurrently on one connection and waits for every
// response, writing each payload into the matching dsts entry (zero-copy). Unlike
// ReadPipeline it is safe to call from many goroutines at once: the async reader
// interleaves their requests, keeping a single stream's pipeline full.
func (s *Session) ReadChunks(handle [8]byte, reqs []ReadRequest, dsts [][]byte) error {
	if len(reqs) == 0 {
		return nil
	}
	ws := make([]*readWaiter, len(reqs))
	var firstErr error
	for i := range reqs {
		w, err := s.submitRead(handle, reqs[i].Offset, dsts[i])
		if err != nil {
			firstErr = err
			break
		}
		ws[i] = w
	}
	// Drain every submitted read so the caller's buffers are not reused while a
	// response is still in flight, even on the error path.
	for i := range ws {
		if ws[i] == nil {
			continue
		}
		if e := <-ws[i].done; e != nil && firstErr == nil {
			firstErr = e
		}
	}
	return firstErr
}

// ensureReaderLocked starts the async reader goroutine if it is not already
// running and the session is not broken. Caller must hold s.mu.
func (s *Session) ensureReaderLocked() {
	if s.running || s.broken != nil {
		return
	}
	if s.waiters == nil {
		s.waiters = make(map[uint32]*readWaiter)
	}
	s.running = true
	s.stopReq = false
	done := make(chan struct{})
	s.readerDone = done
	go s.readLoop(done)
}

// readLoop drains 0x07 read responses and dispatches payloads to waiters by seq.
func (s *Session) readLoop(done chan struct{}) {
	defer close(done)
	for {
		hdr := make([]byte, 16)
		if _, err := readFull(s.conn, hdr); err != nil {
			s.readerExit(err)
			return
		}
		if m := binary.LittleEndian.Uint32(hdr[0:4]); m != magic {
			s.readerExit(fmt.Errorf("bad magic 0x%08x", m))
			return
		}
		cmd := binary.LittleEndian.Uint32(hdr[4:8])
		psz := binary.LittleEndian.Uint32(hdr[8:12])
		seq := binary.LittleEndian.Uint32(hdr[12:16])

		params := make([]byte, psz)
		if _, err := readFull(s.conn, params); err != nil {
			s.readerExit(err)
			return
		}

		if cmd == 0x01 {
			var ecode uint32
			if psz >= 4 {
				ecode = binary.LittleEndian.Uint32(params[0:4])
			}
			msg := ""
			if psz >= 16 {
				if msglen := binary.LittleEndian.Uint32(params[12:16]); msglen > 0 && msglen < (1<<20) {
					buf := make([]byte, msglen)
					if _, err := readFull(s.conn, buf); err == nil {
						msg = string(buf)
					}
				}
			}
			s.readerExit(fmt.Errorf("NFC block error 0x%x: %s", ecode, msg))
			return
		}
		if cmd != 0x07 {
			s.readerExit(fmt.Errorf("unexpected response cmd 0x%x", cmd))
			return
		}

		s.mu.Lock()
		w := s.waiters[seq]
		if w != nil {
			delete(s.waiters, seq)
		}
		s.mu.Unlock()
		if w == nil {
			s.readerExit(fmt.Errorf("unexpected response seq %d", seq))
			return
		}

		if len(params) >= 4 {
			if status := binary.LittleEndian.Uint32(params[0:4]); status != 0 {
				w.done <- fmt.Errorf("read error at seq %d: status=0x%x", seq, status)
				s.readerExit(fmt.Errorf("read status 0x%x", status))
				return
			}
		}
		if _, err := readFull(s.conn, w.buf); err != nil {
			w.done <- err
			s.readerExit(err)
			return
		}
		w.done <- nil
	}
}

// readerExit tears down the reader on stop or error, failing any outstanding
// waiters. A deliberate stop (StopReader) does not mark the session broken, so
// the reader can be restarted by the next ReadChunks.
func (s *Session) readerExit(err error) {
	s.mu.Lock()
	s.running = false
	stopping := s.stopReq
	if !stopping && s.broken == nil {
		s.broken = err
	}
	ws := s.waiters
	s.waiters = make(map[uint32]*readWaiter)
	s.mu.Unlock()

	for _, w := range ws {
		w.done <- err
	}
}

// StopReader pauses the async reader at a message boundary and waits for it to
// exit, leaving the connection synced for a subsequent synchronous command. It
// is a no-op if the reader is not running. Callers must ensure no async read is
// in flight (e.g. by holding a lock that excludes ReadChunks).
func (s *Session) StopReader() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.stopReq = true
	done := s.readerDone
	s.mu.Unlock()

	// Unblock the reader's pending Read, then restore the deadline.
	_ = s.conn.SetReadDeadline(time.Now())
	<-done
	_ = s.conn.SetReadDeadline(time.Time{})

	s.mu.Lock()
	s.stopReq = false
	s.mu.Unlock()
}

func (s *Session) recv() ([]byte, error) {
	hdr := make([]byte, 16)
	if _, err := readFull(s.conn, hdr); err != nil {
		return nil, err
	}
	m := binary.LittleEndian.Uint32(hdr[0:4])
	if m != magic {
		return nil, fmt.Errorf("bad magic 0x%08x", m)
	}
	psz := binary.LittleEndian.Uint32(hdr[8:12])
	params := make([]byte, psz)
	if _, err := readFull(s.conn, params); err != nil {
		return nil, err
	}
	return params, nil
}

func (s *Session) recvOrError() ([]byte, error) {
	hdr := make([]byte, 16)
	if _, err := readFull(s.conn, hdr); err != nil {
		return nil, err
	}
	m := binary.LittleEndian.Uint32(hdr[0:4])
	if m != magic {
		return nil, fmt.Errorf("bad magic 0x%08x", m)
	}
	cmd := binary.LittleEndian.Uint32(hdr[4:8])
	psz := binary.LittleEndian.Uint32(hdr[8:12])
	params := make([]byte, psz)
	if _, err := readFull(s.conn, params); err != nil {
		return nil, err
	}
	if cmd == 0x01 {
		ecode := binary.LittleEndian.Uint32(params[0:4])
		msglen := binary.LittleEndian.Uint32(params[12:16])
		msg := ""
		if msglen > 0 && msglen < 10000 {
			buf := make([]byte, msglen)
			if _, err := readFull(s.conn, buf); err == nil {
				msg = string(buf)
			}
		}
		return nil, fmt.Errorf("NFC block error 0x%x: %s", ecode, msg)
	}
	return params, nil
}

func readFull(r io.Reader, buf []byte) (int, error) {
	n := 0
	for n < len(buf) {
		m, err := r.Read(buf[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}
