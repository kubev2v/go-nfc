package main

import (
	"C"
	"context"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/kubev2v/go-nfc/internal/nfcblock"
	"github.com/kubev2v/go-nfc/pkg/nfc"
	"libguestfs.org/nbdkit"
)

const pluginName = "nfc"

const (
	defaultSessions  = 1
	defaultPipeline  = 16
	defaultMultiConn = true
)

type nfcPlugin struct {
	nbdkit.Plugin
}

type nfcConnection struct {
	nbdkit.Connection
}

type diskLease struct {
	client *nfc.Client
	disk   *nfc.Disk
}

func (l *diskLease) close(ctx context.Context) {
	if l.disk != nil {
		_ = l.disk.Close()
		l.disk = nil
	}
	if l.client != nil {
		_ = l.client.Close(ctx)
		l.client = nil
	}
}

// sessionPool shares a set of NFC connections across concurrent PReads. Each
// connection's nfcblock session multiplexes concurrent reads over one TCP
// stream, so reads are no longer serialized per connection: PReads round-robin
// across leases and use them simultaneously. With sessions=1 this still keeps a
// single high-latency stream's pipeline full from all nbdkit worker threads.
type sessionPool struct {
	leases []*diskLease
	rr     uint64
}

func (p *sessionPool) pick() *diskLease {
	if len(p.leases) == 1 {
		return p.leases[0]
	}
	i := atomic.AddUint64(&p.rr, 1)
	return p.leases[int(i%uint64(len(p.leases)))]
}

func (p *sessionPool) closeAll(ctx context.Context) {
	for _, l := range p.leases {
		l.close(ctx)
	}
}

var (
	cfgMu        sync.Mutex
	cfg          nfc.Config
	sessions     int
	pipeline     int
	multiConn    bool
	multiConnSet bool

	diskPathMu sync.Mutex
	diskPath   string

	poolMu   sync.RWMutex
	pool     *sessionPool
	diskSize uint64
)

var version = "undefined"

func (p *nfcPlugin) Version() string {
	return version
}

func (p *nfcPlugin) ConfigHelp() string {
	return `
server=SERVER    (required) Name of the remote host
user=USER        (required) User name, eg user=root
password=+FILE   (required) File containing password
thumbprint=SHA1             SHA1 thumbprint of server
cookie=COOKIE               Authentication cookie
nfchostport=PORT            Port number to use, default 902
sessions=N                  Number of connections, default 1
pipeline=N                  Number of pipelined requests, default 16
multiconn=true|false        Enable multi-conn, default true
vm=NAME          (required) Virtual machine
vm=moref=MOREF              ... or moref of VM
vm=uuid=UUID                ... or UUID of VM
file=FILENAME               Remote filename
snapshot=MOREF              Snapshot
insecure=true|false         Do not verify TLS certificate, default false
`
}

func (p *nfcPlugin) Config(key, value string) error {
	cfgMu.Lock()
	defer cfgMu.Unlock()

	switch key {
	case "server":
		cfg.Server = value
	case "user":
		cfg.User = value
	case "password":
		pass, err := nbdkit.ReadPassword(value)
		if err != nil {
			return fmt.Errorf("password: %w", err)
		}
		cfg.Password = pass
	case "thumbprint":
		cfg.Thumbprint = value
	case "cookie":
		cfg.Cookie = value
	case "port":
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("port: %w", err)
		}
		cfg.Port = n
	case "nfchostport":
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("nfchostport: %w", err)
		}
		cfg.NfcHostPort = n
	case "sessions":
		n, err := parsePositiveInt("sessions", value)
		if err != nil {
			return err
		}
		sessions = n
	case "pipeline":
		n, err := parsePositiveInt("pipeline", value)
		if err != nil {
			return err
		}
		pipeline = n
	case "multiconn":
		b, err := nbdkit.ParseBool(value)
		if err != nil {
			return fmt.Errorf("multiconn: %w", err)
		}
		multiConn = b
		multiConnSet = true
	case "vm":
		name, uuid, moref := nfc.ParseVM(value)
		cfg.VMName = name
		cfg.VMUUID = uuid
		cfg.VMMoref = moref
	case "file", "disk":
		diskPathMu.Lock()
		diskPath = value
		diskPathMu.Unlock()
	case "snapshot":
		cfg.Snapshot = value
	case "insecure":
		b, err := nbdkit.ParseBool(value)
		if err != nil {
			return fmt.Errorf("insecure: %w", err)
		}
		cfg.Insecure = b
	case "libdir", "transports", "compression", "unbuffered", "config",
		"vimapiver", "single-link":
		// nbdkit-vddk parameters ignored so virt-v2v/CDI can drop in this plugin.
		return nil
	default:
		return nbdkit.PluginError{Errmsg: fmt.Sprintf("unknown parameter %q", key)}
	}
	return nil
}

func (p *nfcPlugin) ConfigComplete() error {
	cfgMu.Lock()
	defer cfgMu.Unlock()

	if cfg.Server == "" {
		return nbdkit.PluginError{Errmsg: "server= parameter is required"}
	}
	if cfg.User == "" {
		return nbdkit.PluginError{Errmsg: "user= parameter is required"}
	}
	if cfg.Password == "" {
		return nbdkit.PluginError{Errmsg: "password= parameter is required"}
	}
	if cfg.VMName == "" && cfg.VMUUID == "" && cfg.VMMoref == "" {
		return nbdkit.PluginError{Errmsg: "vm= parameter is required (name, uuid=, or moref=)"}
	}
	if sessions == 0 {
		sessions = defaultSessions
	}
	if pipeline == 0 {
		pipeline = defaultPipeline
	}
	if !multiConnSet {
		multiConn = defaultMultiConn && sessions > 1
	}
	cfg.ReadPipelineDepth = pipeline
	return nil
}

func openLease(ctx context.Context, c nfc.Config, path string) (*diskLease, error) {
	nc, err := nfc.Connect(ctx, c)
	if err != nil {
		return nil, err
	}
	d, err := nc.OpenDiskLite(ctx, path)
	if err != nil {
		_ = nc.Close(ctx)
		return nil, err
	}
	return &diskLease{client: nc, disk: d}, nil
}

func (p *nfcPlugin) GetReady() error {
	cfgMu.Lock()
	c := cfg
	n := sessions
	pipe := pipeline
	mc := multiConn
	cfgMu.Unlock()
	if n == 0 {
		n = defaultSessions
	}

	diskPathMu.Lock()
	path := diskPath
	diskPathMu.Unlock()

	ctx := context.Background()
	var leases []*diskLease
	for i := 0; i < n; i++ {
		l, err := openLease(ctx, c, path)
		if err != nil {
			for _, x := range leases {
				x.close(ctx)
			}
			return err
		}
		leases = append(leases, l)
	}
	sp := &sessionPool{leases: leases}

	size := uint64(leases[0].disk.Size())
	host := ""
	if t := leases[0].client.Ticket(); t != nil {
		host = t.NfcHost
	}

	poolMu.Lock()
	pool = sp
	diskSize = size
	poolMu.Unlock()

	if c.Snapshot != "" {
		nbdkit.Debug(fmt.Sprintf("snapshot = %s", c.Snapshot))
	}
	if host != "" {
		nbdkit.Debug(fmt.Sprintf("NFC host = %s", host))
	}
	nbdkit.Debug(fmt.Sprintf("NFC sessions = %d", n))
	nbdkit.Debug(fmt.Sprintf("NFC pipeline = %d", pipe))
	nbdkit.Debug(fmt.Sprintf("NFC multiconn = %v", mc))
	return nil
}

func (p *nfcPlugin) Unload() {
	poolMu.Lock()
	sp := pool
	pool = nil
	poolMu.Unlock()
	if sp != nil {
		sp.closeAll(context.Background())
	}
}

func (p *nfcPlugin) DumpPlugin() {
	fmt.Println("nfc_has_nfchostport=1")
	fmt.Println("nfc_vddk_compatible_params=1")
	fmt.Println("nfc_has_sessions=1")
	fmt.Println("nfc_has_pipeline=1")
	fmt.Println("nfc_has_multiconn=1")
}

func (p *nfcPlugin) Open(readonly bool) (nbdkit.ConnectionInterface, error) {
	poolMu.RLock()
	defer poolMu.RUnlock()
	if pool == nil {
		return nil, nbdkit.PluginError{Errmsg: "NFC session pool not ready"}
	}
	return &nfcConnection{}, nil
}

func (c *nfcConnection) GetSize() (uint64, error) {
	poolMu.RLock()
	defer poolMu.RUnlock()
	if diskSize == 0 {
		return 0, nbdkit.PluginError{Errmsg: "disk size unknown"}
	}
	return diskSize, nil
}

func (c *nfcConnection) CanMultiConn() (bool, error) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	return multiConn && sessions > 1, nil
}

func (c *nfcConnection) PRead(buf []byte, offset uint64, flags uint32) error {
	poolMu.RLock()
	sp := pool
	poolMu.RUnlock()
	if sp == nil {
		return nbdkit.PluginError{Errmsg: "NFC session pool not ready"}
	}

	lease := sp.pick()

	n, err := lease.disk.ReadAt(buf, int64(offset))
	if err != nil {
		return err
	}
	if n != len(buf) {
		return nbdkit.PluginError{Errmsg: "short read"}
	}
	return nil
}

func parsePositiveInt(key, value string) (int, error) {
	n, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	if n < 1 {
		return 0, nbdkit.PluginError{Errmsg: key + "= must be >= 1"}
	}
	return n, nil
}

// Extents cache.  We populate this the first time extents is called.
// This is safe since we do not support writes.
var (
	extentsMu    sync.Mutex
	extentsCache []nfcblock.AllocatedExtent
	extentsDone  bool
	extentsErr   error
)

func getExtentsCache() ([]nfcblock.AllocatedExtent, error) {
	extentsMu.Lock()
	defer extentsMu.Unlock()
	if extentsDone {
		return extentsCache, extentsErr
	}

	poolMu.RLock()
	sp := pool
	poolMu.RUnlock()
	if sp == nil {
		extentsErr = fmt.Errorf("pool not ready for extents query")
		return nil, extentsErr
	}

	// Round-robin pool: pick() does not check the lease out, so this cannot
	// starve concurrent PReads. QueryAllocatedBlocks takes the disk write lock
	// (waiting for in-flight reads to drain) and pauses the async reader, so the
	// synchronous allocation query cannot race the reader goroutine.
	lease := sp.pick()

	nbdkit.Debug("querying allocated blocks for extents cache")
	var extents []nfcblock.AllocatedExtent
	extents, extentsErr = lease.disk.QueryAllocatedBlocks()
	if extentsErr != nil || len(extents) == 0 {
		nbdkit.Debug(fmt.Sprintf("QueryAllocatedBlocks fallback: %v",
			extentsErr))
		extentsErr = nil
		poolMu.RLock()
		size := diskSize
		poolMu.RUnlock()
		extents = []nfcblock.AllocatedExtent{{Offset: 0,
			Length: size, Type: 0}}
	} else {
		nbdkit.Debug(fmt.Sprintf("extents cache: %d entries",
			len(extents)))
	}
	extentsCache = extents
	extentsDone = true
	return extentsCache, nil
}

func (c *nfcConnection) CanExtents() (bool, error) {
	return true, nil
}

func (c *nfcConnection) Extents(count uint32, offset uint64,
	flags uint32) ([]nbdkit.Extent, error) {

	cache, err := getExtentsCache()
	if err != nil {
		nbdkit.Debug(fmt.Sprintf("extents error: %v", err))
		return nil, err
	}
	// nbdkit can abort on an extent that is longer than the request.
	clipped := nfcblock.ClipExtents(cache, offset, uint64(count))
	extents := make([]nbdkit.Extent, len(clipped))
	for i, e := range clipped {
		// Type is compatible so we can just copy it
		extents[i] = nbdkit.Extent{Offset: e.Offset, Length: e.Length, Type: e.Type}
	}
	return extents, nil
}

//export plugin_init
func plugin_init() unsafe.Pointer {
	return nbdkit.PluginInitialize(pluginName, &nfcPlugin{})
}

func main() {}
