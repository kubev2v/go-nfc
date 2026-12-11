package nfc

// Config holds connection parameters compatible with nbdkit-vddk-plugin.
//
// Remote connection requires server, user, password, and vm (name, uuid, or moref).
// Optional: thumbprint, cookie, port (default 443), nfchostport (default 902).
//
// Connect to the ESXi host directly (server=esxi, user=root) or to vCenter
// (server=vcenter, user=administrator@...). Same parameters as nbdkit vddk.
type Config struct {
	Server      string // hostname or URL (nbdkit: server=)
	User        string // nbdkit: user=
	Password    string // nbdkit: password=
	Thumbprint  string // nbdkit: thumbprint= (SHA1, colons); pins server cert when set
	Cookie      string // nbdkit: cookie= (SOAP session cookie; optional session reuse)
	Port        int    // nbdkit: port= (SOAP, default 443)
	NfcHostPort int    // nbdkit: nfchostport= (default 902)
	Insecure    bool   // nbdkit: insecure=1 — skip TLS verification (avoid in production)

	VMName  string // VM display name
	VMUUID  string // BIOS UUID
	VMMoref string // nbdkit: vm=moref=vm-16 or moref=2

	// Snapshot is a snapshot name, tree path, or moRef (nbdkit: snapshot=).
	// When set, OpenDisk resolves the disk path from snapshot hardware unless
	// file= already points at a snapshot-era VMDK.
	Snapshot string

	// ReadPipelineDepth is the number of in-flight NFC block reads issued before
	// waiting for responses. 0 uses DefaultReadPipelineDepth (4, matching VDDK
	// nfcAio.Session.BufCount). The nbdkit plugin sets this from pipeline=.
	ReadPipelineDepth int
}

// DefaultReadPipelineDepth matches VDDK nfcAio.Session.BufCount.
const DefaultReadPipelineDepth = 4
