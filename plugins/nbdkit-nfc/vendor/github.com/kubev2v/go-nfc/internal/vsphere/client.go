package vsphere

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/kubev2v/go-nfc/internal/tlspin"
	"github.com/vmware/govmomi"
	"github.com/vmware/govmomi/find"
	"github.com/vmware/govmomi/object"
	"github.com/vmware/govmomi/session"
	"github.com/vmware/govmomi/vim25"
	"github.com/vmware/govmomi/vim25/mo"
	"github.com/vmware/govmomi/vim25/soap"
	"github.com/vmware/govmomi/vim25/types"
)

// Client wraps a vSphere session and VM metadata.
type Client struct {
	Server      string
	Host        string
	User        string
	Password    string
	Thumbprint  string
	Cookie      string
	Port        int
	NfcHostPort int
	Insecure    bool
	Session     *session.Manager
	VimClient   *govmomi.Client
	VM          mo.VirtualMachine
	VMRef       types.ManagedObjectReference
	APICookie   string
	APIVersion  string
}

// ConnectOptions configures a vSphere connection (nbdkit-vddk compatible).
type ConnectOptions struct {
	Server      string
	User        string
	Password    string
	Thumbprint  string
	Cookie      string
	Port        int
	NfcHostPort int
	Insecure    bool
	VMName      string
	VMUUID      string
	VMMoref     string
}

// Connect logs in and resolves the target VM.
func Connect(ctx context.Context, opts ConnectOptions) (*Client, error) {
	host, u, err := parseURL(opts.Server, opts.Port)
	if err != nil {
		return nil, err
	}

	u.User = url.UserPassword(opts.User, opts.Password)
	client, err := connectGovmomi(ctx, u, host, opts)
	if err != nil {
		return nil, fmt.Errorf("vsphere login: %w", err)
	}

	// nbdkit cookie=: session reuse (VIXDISKLIB_CRED_SESSIONID). Stored for API compat.
	_ = opts.Cookie

	sm := session.NewManager(client.Client)
	apiCookie := sessionCookie(client)
	apiVersion := client.Client.ServiceContent.About.ApiVersion

	vm, vmRef, err := findVM(ctx, client, opts.VMName, opts.VMUUID, opts.VMMoref)
	if err != nil {
		client.Logout(ctx)
		return nil, err
	}

	nfcPort := opts.NfcHostPort
	if nfcPort == 0 {
		nfcPort = 902
	}

	return &Client{
		Server:      opts.Server,
		Host:        host,
		User:        opts.User,
		Password:    opts.Password,
		Thumbprint:  opts.Thumbprint,
		Cookie:      opts.Cookie,
		Port:        opts.Port,
		NfcHostPort: nfcPort,
		Insecure:    opts.Insecure,
		Session:     sm,
		VimClient:   client,
		VM:          vm,
		VMRef:       vmRef,
		APICookie:   apiCookie,
		APIVersion:  apiVersion,
	}, nil
}

func parseURL(raw string, port int) (host string, u *url.URL, err error) {
	if port == 0 {
		port = 443
	}
	if !strings.Contains(raw, "://") {
		if ip := net.ParseIP(raw); ip != nil && strings.Contains(raw, ":") {
			raw = "https://[" + raw + "]"
		} else {
			raw = "https://" + raw
		}
	}
	u, err = url.Parse(raw)
	if err != nil {
		return "", nil, fmt.Errorf("parse url: %w", err)
	}
	host = u.Hostname()
	if u.Port() == "" {
		u.Host = net.JoinHostPort(host, strconv.Itoa(port))
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/sdk"
	}
	return host, u, nil
}

func connectGovmomi(ctx context.Context, u *url.URL, host string, opts ConnectOptions) (*govmomi.Client, error) {
	soapClient := soap.NewClient(u, opts.Insecure)
	if opts.Thumbprint != "" {
		soapClient.SetThumbprint(host, opts.Thumbprint)
		// Also pin via TLSClientConfig: SetThumbprint only hooks DialTLS, which
		// net/http skips for proxied HTTPS (HTTP_PROXY/HTTPS_PROXY).
		if !opts.Insecure {
			soapClient.DefaultTransport().TLSClientConfig = tlspin.Config(host, opts.Thumbprint)
		}
	}
	vimClient, err := vim25.NewClient(ctx, soapClient)
	if err != nil {
		return nil, err
	}
	c := &govmomi.Client{
		Client:         vimClient,
		SessionManager: session.NewManager(vimClient),
	}
	if u.User != nil {
		if err := c.Login(ctx, u.User); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func findVM(ctx context.Context, client *govmomi.Client, name, uuid, moref string) (mo.VirtualMachine, types.ManagedObjectReference, error) {
	if moref != "" {
		moref = strings.TrimPrefix(moref, "moref=")
		ref := types.ManagedObjectReference{Type: "VirtualMachine", Value: moref}
		vm := object.NewVirtualMachine(client.Client, ref)
		var out mo.VirtualMachine
		if err := vm.Properties(ctx, vm.Reference(), nil, &out); err != nil {
			return mo.VirtualMachine{}, types.ManagedObjectReference{}, fmt.Errorf("vm moref %q: %w", moref, err)
		}
		return out, vm.Reference(), nil
	}

	if uuid != "" {
		searchIndex := object.NewSearchIndex(client.Client)
		ref, err := searchIndex.FindByUuid(ctx, nil, uuid, true, nil)
		if err != nil {
			return mo.VirtualMachine{}, types.ManagedObjectReference{}, fmt.Errorf("find vm by uuid %q: %w", uuid, err)
		}
		vm := object.NewVirtualMachine(client.Client, ref.Reference())
		var out mo.VirtualMachine
		if err := vm.Properties(ctx, vm.Reference(), nil, &out); err != nil {
			return mo.VirtualMachine{}, types.ManagedObjectReference{}, fmt.Errorf("vm properties: %w", err)
		}
		return out, vm.Reference(), nil
	}

	if name == "" {
		return mo.VirtualMachine{}, types.ManagedObjectReference{}, fmt.Errorf("vm name, uuid, or moref required")
	}

	vm, err := findVMByName(ctx, client, name)
	if err != nil {
		return mo.VirtualMachine{}, types.ManagedObjectReference{}, err
	}
	var out mo.VirtualMachine
	if err := vm.Properties(ctx, vm.Reference(), nil, &out); err != nil {
		return mo.VirtualMachine{}, types.ManagedObjectReference{}, fmt.Errorf("vm properties: %w", err)
	}
	return out, vm.Reference(), nil
}

func findVMByName(ctx context.Context, client *govmomi.Client, name string) (*object.VirtualMachine, error) {
	finder := find.NewFinder(client.Client, true)
	vm, err := finder.VirtualMachine(ctx, name)
	if err == nil {
		return vm, nil
	}
	dcs, err := finder.DatacenterList(ctx, "*")
	if err != nil {
		return nil, fmt.Errorf("find vm %q: %w", name, err)
	}
	for _, dc := range dcs {
		finder.SetDatacenter(dc)
		vm, err := finder.VirtualMachine(ctx, name)
		if err == nil {
			return vm, nil
		}
	}
	return nil, fmt.Errorf("find vm %q: not found in any datacenter", name)
}

// Logout ends the vSphere session.
func (c *Client) Logout(ctx context.Context) error {
	if c.VimClient == nil {
		return nil
	}
	return c.VimClient.Logout(ctx)
}

// FirstDiskPath returns the datastore path of the first virtual disk.
func (c *Client) FirstDiskPath() (string, error) {
	return c.ResolveDiskPath("")
}

// ResolveDiskPath maps an empty path, basename, or datastore path to the VM disk FileName.
func (c *Client) ResolveDiskPath(diskPath string) (string, error) {
	if c.VM.Config == nil {
		return "", fmt.Errorf("vm has no config")
	}
	diskPath = strings.TrimSpace(diskPath)
	if diskPath == "" {
		for _, dev := range c.VM.Config.Hardware.Device {
			disk, ok := dev.(*types.VirtualDisk)
			if !ok || disk.Backing == nil {
				continue
			}
			if path := diskPathFromBacking(disk.Backing); path != "" {
				return path, nil
			}
		}
		return "", fmt.Errorf("no virtual disk found on vm %q", c.VM.Name)
	}
	path, ok, err := diskPathInDevices(c.VM.Config.Hardware.Device, diskPath)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("disk %q not found on vm %q", diskPath, c.VM.Name)
	}
	return path, nil
}

// DiskCapacityBytes returns capacity of the disk matching path, or first disk.
func (c *Client) DiskCapacityBytes(diskPath string) (int64, error) {
	for _, dev := range c.VM.Config.Hardware.Device {
		disk, ok := dev.(*types.VirtualDisk)
		if !ok || disk.Backing == nil {
			continue
		}
		path := diskPathFromBacking(disk.Backing)
		if diskPath != "" && !pathsMatch(path, diskPath) {
			continue
		}
		if disk.CapacityInBytes > 0 {
			return disk.CapacityInBytes, nil
		}
		if disk.CapacityInKB > 0 {
			return disk.CapacityInKB * 1024, nil
		}
	}
	return 0, fmt.Errorf("disk capacity not found")
}

func diskPathFromBacking(b types.BaseVirtualDeviceBackingInfo) string {
	switch x := b.(type) {
	case *types.VirtualDiskFlatVer2BackingInfo:
		return x.FileName
	case *types.VirtualDiskSparseVer2BackingInfo:
		return x.FileName
	case *types.VirtualDiskRawDiskMappingVer1BackingInfo:
		return x.FileName
	}
	return ""
}

func (c *Client) DiskEncrypted(diskPath string) bool {
	for _, dev := range c.VM.Config.Hardware.Device {
		disk, ok := dev.(*types.VirtualDisk)
		if !ok || disk.Backing == nil {
			continue
		}
		path := diskPathFromBacking(disk.Backing)
		if diskPath != "" && !pathsMatch(path, diskPath) {
			continue
		}
		var keyID *types.CryptoKeyId
		switch b := disk.Backing.(type) {
		case *types.VirtualDiskFlatVer2BackingInfo:
			keyID = b.KeyId
		case *types.VirtualDiskSparseVer2BackingInfo:
			keyID = b.KeyId
		case *types.VirtualDiskSeSparseBackingInfo:
			keyID = b.KeyId
		}
		return keyID != nil
	}
	return false
}

func sessionCookie(client *govmomi.Client) string {
	u := client.URL()
	if client.Client == nil || client.Client.Jar == nil {
		return ""
	}
	for _, c := range client.Client.Jar.Cookies(u) {
		if c.Name == "vmware_soap_session" {
			return c.Name + "=" + c.Value
		}
	}
	return ""
}

// HostSystem returns the ESXi host managing this VM, if known.
func (c *Client) HostSystem(ctx context.Context) (*object.HostSystem, error) {
	if c.VM.Runtime.Host == nil {
		return nil, fmt.Errorf("vm has no host reference")
	}
	return object.NewHostSystem(c.VimClient.Client, *c.VM.Runtime.Host), nil
}
