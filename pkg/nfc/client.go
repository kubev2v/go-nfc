package nfc

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/kubev2v/go-nfc/internal/authd"
	"github.com/kubev2v/go-nfc/internal/nfcblock"
	"github.com/kubev2v/go-nfc/internal/vsphere"
)

// DefaultMetadataKeys are VMDK descriptor keys queried after open.
var DefaultMetadataKeys = []string{
	"adapterType", "uuid",
	"geometry.cylinders", "geometry.heads", "geometry.sectors",
	"isDigest", "logicalSectorSize", "physicalSectorSize",
	"isNativeLinkedClone", "iofilters", "KMFilters", "sidecars",
}

// Client provides NFC disk access for a VM.
type Client struct {
	vsphere       *vsphere.Client
	conn          *authd.Conn
	nfcblock      *nfcblock.Session
	ticket        *vsphere.Ticket
	snapshot      string
	pipelineDepth int
}

// Connect establishes a vSphere session and NFC ticket (authd dials on OpenDisk).
func Connect(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.Port == 0 {
		cfg.Port = 443
	}
	depth := cfg.ReadPipelineDepth
	if depth < 1 {
		depth = DefaultReadPipelineDepth
	}

	vs, err := vsphere.Connect(ctx, vsphere.ConnectOptions{
		Server:      cfg.Server,
		User:        cfg.User,
		Password:    cfg.Password,
		Thumbprint:  cfg.Thumbprint,
		Cookie:      cfg.Cookie,
		Port:        cfg.Port,
		NfcHostPort: cfg.NfcHostPort,
		Insecure:    cfg.Insecure,
		VMName:      cfg.VMName,
		VMUUID:      cfg.VMUUID,
		VMMoref:     cfg.VMMoref,
	})
	if err != nil {
		return nil, err
	}

	ticket, err := vs.AcquireTicket(ctx)
	if err != nil {
		vs.Logout(ctx)
		return nil, fmt.Errorf("nfc ticket: %w", err)
	}

	return &Client{
		vsphere:       vs,
		ticket:        ticket,
		snapshot:      cfg.Snapshot,
		pipelineDepth: depth,
	}, nil
}

// VSphere returns the underlying vSphere client (for tests).
func (c *Client) VSphere() *vsphere.Client {
	return c.vsphere
}

// Ticket returns the NFC ticket (for tests).
func (c *Client) Ticket() *vsphere.Ticket {
	return c.ticket
}

// OpenDisk opens the first VM disk or the disk at path.
// When Config.Snapshot is set, diskPath may be empty or a current-VM path; it is
// resolved to the snapshot-era VMDK before opening over NFC.
func (c *Client) OpenDisk(ctx context.Context, diskPath string) (*Disk, error) {
	return c.openDisk(ctx, diskPath, true)
}

// OpenDiskLite opens a disk without querying NFC block metadata keys (faster for nbdkit).
func (c *Client) OpenDiskLite(ctx context.Context, diskPath string) (*Disk, error) {
	return c.openDisk(ctx, diskPath, false)
}

func (c *Client) openDisk(ctx context.Context, diskPath string, fetchMetadata bool) (*Disk, error) {
	var capacity int64
	var err error

	if c.snapshot != "" {
		diskPath, err = c.vsphere.SnapshotDiskPath(ctx, c.snapshot, diskPath)
		if err != nil {
			return nil, fmt.Errorf("snapshot disk path: %w", err)
		}
		capacity, err = c.vsphere.SnapshotDiskCapacityBytes(ctx, c.snapshot, diskPath)
		if err != nil {
			return nil, fmt.Errorf("snapshot disk capacity: %w", err)
		}
	} else {
		diskPath, err = c.vsphere.ResolveDiskPath(diskPath)
		if err != nil {
			return nil, err
		}
	}

	if c.conn == nil {
		if c.vsphere.DiskEncrypted(diskPath) {
			if strings.Contains(c.ticket.Service, "vpxa") {
				c.ticket.Service = "vpxa-nfcssl"
			} else {
				c.ticket.Service = "nfcssl"
			}
		}
		nfcPort := c.vsphere.NfcHostPort
		if nfcPort == 0 {
			nfcPort = c.ticket.Port
		}
		conn, err := authd.Dial(authd.DialOptions{
			Host:       c.ticket.NfcHost,
			Port:       nfcPort,
			Session:    c.ticket.SessionID,
			Service:    c.ticket.Service,
			Thumbprint: c.ticket.SSLThumbprint,
			User:       c.vsphere.User,
			Password:   c.vsphere.Password,
			Insecure:   c.vsphere.Insecure,
		})
		if err != nil {
			return nil, fmt.Errorf("authd dial: %w", err)
		}
		sess := nfcblock.NewSession(conn)
		if err := sess.Init(); err != nil {
			conn.Close()
			return nil, fmt.Errorf("nfcblock init: %w", err)
		}
		c.conn = conn
		c.nfcblock = sess
	}

	open, err := c.nfcblock.Open(diskPath)
	if err != nil {
		if c.vsphere.DiskEncrypted(diskPath) {
			return nil, fmt.Errorf("open encrypted disk %s: %w (needs Cryptographer.Access and NBDSSL/nfcssl)", diskPath, err)
		}
		return nil, fmt.Errorf("open disk: %w", err)
	}

	if capacity == 0 {
		capacity, err = c.vsphere.DiskCapacityBytes(diskPath)
		if err != nil {
			capacity = int64(open.Cylinders) * int64(open.Heads) * int64(open.Sectors) * int64(open.SectorSize)
		}
	}

	metadata := make(map[string]string)
	if fetchMetadata {
		metadata = make(map[string]string, len(DefaultMetadataKeys))
		for _, key := range DefaultMetadataKeys {
			val, err := c.nfcblock.GetMetadata(open.Handle, key)
			if err != nil {
				return nil, fmt.Errorf("metadata %q: %w", key, err)
			}
			metadata[key] = val
		}
	}

	return &Disk{
		client:     c,
		path:       diskPath,
		handle:     open.Handle,
		sectorSize: open.SectorSize,
		size:       capacity,
		metadata:   metadata,
	}, nil
}

// Close tears down NFC and vSphere sessions.
//
// The TCP socket is closed first so a concurrent ReadAt cannot deadlock
// with NFC block Disconnect on the same conn. Polite Disconnect is best-effort
// after that (it will usually fail). Do not put an I/O deadline on this
// conn: SetDeadline is conn-wide and would abort in-flight reads on a slow
// path. Logout still uses ctx.
func (c *Client) Close(ctx context.Context) error {
	var err error
	if c.conn != nil {
		if cerr := c.conn.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}
	if c.nfcblock != nil {
		_ = c.nfcblock.Disconnect()
	}
	if c.vsphere != nil {
		if lerr := c.vsphere.Logout(ctx); lerr != nil && err == nil {
			err = lerr
		}
	}
	return err
}

// Disk represents an open virtual disk over NFC.
type Disk struct {
	client     *Client
	path       string
	handle     [8]byte
	sectorSize uint32
	size       int64
	metadata   map[string]string
	mu         sync.RWMutex
	closed     bool
}

// Path returns the VMDK datastore path.
func (d *Disk) Path() string { return d.path }

// SectorSize returns the logical sector size in bytes.
func (d *Disk) SectorSize() uint32 { return d.sectorSize }

// Size returns disk capacity in bytes.
func (d *Disk) Size() int64 { return d.size }

// Metadata returns disk metadata key/value pairs.
func (d *Disk) Metadata() map[string]string {
	out := make(map[string]string, len(d.metadata))
	for k, v := range d.metadata {
		out[k] = v
	}
	return out
}

const maxReadChunk = 65536 // ESXi 7 misaligns NFC block stream after single reads > 64 KiB

type readChunk struct {
	offset int64
	length int
	dest   int
}

// ReadAt reads data at offset. Safe for concurrent callers: reads take a shared
// lock and are multiplexed over the connection by the nfcblock async reader, so
// many in-flight reads keep a single high-latency TCP stream's pipeline full.
// Close takes the exclusive lock, so it waits for outstanding reads to drain.
func (d *Disk) ReadAt(p []byte, off int64) (int, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed {
		return 0, fmt.Errorf("disk closed")
	}
	if off < 0 || off >= d.size {
		return 0, fmt.Errorf("read out of range")
	}
	n := len(p)
	if off+int64(n) > d.size {
		n = int(d.size - off)
	}
	if n == 0 {
		return 0, nil
	}

	ss := int64(d.sectorSize)
	if ss <= 0 {
		ss = 512
	}
	alignedOff := off / ss * ss
	alignedEnd := ((off + int64(n) + ss - 1) / ss) * ss
	if alignedEnd > d.size {
		alignedEnd = d.size
	}
	alignedN := int(alignedEnd - alignedOff)

	nChunks := (alignedN + maxReadChunk - 1) / maxReadChunk
	chunks := make([]readChunk, 0, nChunks)
	for total := 0; total < alignedN; {
		length := alignedN - total
		if length > maxReadChunk {
			length = maxReadChunk
		}
		chunks = append(chunks, readChunk{
			offset: alignedOff + int64(total),
			length: length,
			dest:   total,
		})
		total += length
	}

	tmp := p
	needAlign := alignedOff != off || alignedN != n
	if needAlign {
		tmp = make([]byte, alignedN)
	}

	// Submit every chunk of this read at once; the async reader keeps them all in
	// flight concurrently (and interleaves chunks from other ReadAt callers on the
	// same connection). Payloads land zero-copy in the matching slice of tmp.
	reqs := make([]nfcblock.ReadRequest, len(chunks))
	dsts := make([][]byte, len(chunks))
	for i, chunk := range chunks {
		reqs[i] = nfcblock.ReadRequest{Offset: chunk.offset, NBytes: chunk.length}
		dsts[i] = tmp[chunk.dest : chunk.dest+chunk.length]
	}
	if err := d.client.nfcblock.ReadChunks(d.handle, reqs, dsts); err != nil {
		return 0, err
	}
	if needAlign {
		return copy(p, tmp[off-alignedOff:off-alignedOff+int64(n)]), nil
	}
	return n, nil
}

// QueryAllocatedBlocks returns the allocation map as a list of extents.
// Each extent has Offset, Length (bytes), and Type (0=allocated, 3=hole|zero).
// Returns nil if the server does not support the query.
func (d *Disk) QueryAllocatedBlocks() ([]nfcblock.AllocatedExtent, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, fmt.Errorf("disk closed")
	}

	const chunkSectors = 128 // 64 KiB per chunk
	const sectorSize = 512
	const chunkBytes = chunkSectors * sectorSize

	if d.size <= 0 {
		return nil, nil
	}

	totalSectors := d.size / sectorSize
	numChunks := int(totalSectors / chunkSectors)
	if numChunks == 0 {
		// Smaller than one query chunk: do not invent a hole; nbdkit extents
		// must cover the export.
		return []nfcblock.AllocatedExtent{{Offset: 0, Length: uint64(d.size), Type: 0}}, nil
	}

	bv, err := d.client.nfcblock.QueryAllocatedBlocks(d.handle, numChunks)
	if err != nil {
		return nil, err
	}
	if bv == nil {
		return []nfcblock.AllocatedExtent{{Offset: 0, Length: uint64(d.size), Type: 0}}, nil
	}

	bvBits := len(bv) * 8
	n := numChunks
	if bvBits < n {
		n = bvBits
	}

	var extents []nfcblock.AllocatedExtent
	for i := 0; i < n; i++ {
		isAlloc := bv[i/8]&(1<<uint(i%8)) != 0
		eType := uint32(3) // hole|zero
		if isAlloc {
			eType = 0 // allocated
		}
		eOff := uint64(i) * chunkBytes
		eLen := uint64(chunkBytes)

		if len(extents) > 0 && extents[len(extents)-1].Type == eType {
			extents[len(extents)-1].Length += eLen
		} else {
			extents = append(extents, nfcblock.AllocatedExtent{
				Offset: eOff,
				Length: eLen,
				Type:   eType,
			})
		}
	}

	covered := uint64(n) * chunkBytes
	if rem := uint64(d.size) - covered; rem > 0 {
		// Bitmap does not describe the tail. Treat it as allocated so sparse
		// copy cannot drop the last partial chunk.
		if len(extents) > 0 && extents[len(extents)-1].Type == 0 {
			extents[len(extents)-1].Length += rem
		} else {
			extents = append(extents, nfcblock.AllocatedExtent{
				Offset: covered,
				Length: rem,
				Type:   0,
			})
		}
	}
	return extents, nil
}

// Close closes the disk handle.
func (d *Disk) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	return d.client.nfcblock.CloseDisk(d.handle)
}
