package vsphere

import (
	"encoding/xml"
	"strconv"
	"strings"
	"testing"

	"github.com/vmware/govmomi/vim25/mo"
	"github.com/vmware/govmomi/vim25/types"
)

func TestParseURL(t *testing.T) {
	host, u, err := parseURL("10.6.46.248", 443)
	if err != nil {
		t.Fatal(err)
	}
	if host != "10.6.46.248" || u.Path != "/sdk" || u.Host != "10.6.46.248:443" {
		t.Fatalf("host=%s url=%s", host, u)
	}
	host, u, err = parseURL("https://vcenter.example/sdk", 0)
	if err != nil {
		t.Fatal(err)
	}
	if host != "vcenter.example" || u.Path != "/sdk" || !strings.HasSuffix(u.Host, ":443") {
		t.Fatalf("host=%s url=%s", host, u)
	}
	host, u, err = parseURL("2001:db8::10", 443)
	if err != nil {
		t.Fatal(err)
	}
	if host != "2001:db8::10" {
		t.Fatalf("IPv6 host=%s url=%s", host, u)
	}
	if u.Host != "[2001:db8::10]:443" {
		t.Fatalf("IPv6 url Host=%s (JoinHostPort required)", u.Host)
	}
}

func TestSDKURLForHost(t *testing.T) {
	if got := sdkURLForHost("esxi", 0); got != "https://esxi:443/sdk" {
		t.Fatalf("default port: %s", got)
	}
	if got := sdkURLForHost("esxi:8443", 443); got != "https://esxi:8443/sdk" {
		t.Fatalf("host with port: %s", got)
	}
	if got := sdkURLForHost("2001:db8::1", 443); got != "https://[2001:db8::1]:443/sdk" {
		t.Fatalf("IPv6: %s", got)
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("abc", 10); got != "abc" {
		t.Fatalf("short: %q", got)
	}
	if got := truncate("abcdef", 3); got != "abc..." {
		t.Fatalf("long: %q", got)
	}
}

func diskBacking(path string) *types.VirtualDiskFlatVer2BackingInfo {
	return &types.VirtualDiskFlatVer2BackingInfo{
		VirtualDeviceFileBackingInfo: types.VirtualDeviceFileBackingInfo{FileName: path},
	}
}

func TestDiskPathFromBacking(t *testing.T) {
	if got := diskPathFromBacking(diskBacking("[ds] a.vmdk")); got != "[ds] a.vmdk" {
		t.Fatal(got)
	}
	if got := diskPathFromBacking(&types.VirtualDiskSparseVer2BackingInfo{
		VirtualDeviceFileBackingInfo: types.VirtualDeviceFileBackingInfo{FileName: "sparse.vmdk"},
	}); got != "sparse.vmdk" {
		t.Fatal(got)
	}
	if got := diskPathFromBacking(&types.VirtualDiskRawDiskMappingVer1BackingInfo{
		VirtualDeviceFileBackingInfo: types.VirtualDeviceFileBackingInfo{FileName: "rdm.vmdk"},
	}); got != "rdm.vmdk" {
		t.Fatal(got)
	}
	if got := diskPathFromBacking(&types.VirtualEthernetCardNetworkBackingInfo{}); got != "" {
		t.Fatal("expected empty")
	}
}

func testVM(path string, capBytes, capKB int64) *Client {
	disk := &types.VirtualDisk{
		CapacityInBytes: capBytes,
		CapacityInKB:    capKB,
	}
	disk.Backing = diskBacking(path)
	var vm mo.VirtualMachine
	vm.ManagedEntity.Name = "test-vm"
	vm.Config = &types.VirtualMachineConfigInfo{
		Hardware: types.VirtualHardware{
			Device: []types.BaseVirtualDevice{
				&types.VirtualIDEController{},
				disk,
			},
		},
	}
	return &Client{VM: vm}
}

func TestFirstDiskPathAndCapacity(t *testing.T) {
	c := testVM("[ds] vm/disk.vmdk", 1024, 0)
	path, err := c.FirstDiskPath()
	if err != nil || path != "[ds] vm/disk.vmdk" {
		t.Fatalf("path %q err=%v", path, err)
	}
	n, err := c.DiskCapacityBytes(path)
	if err != nil || n != 1024 {
		t.Fatalf("cap %d err=%v", n, err)
	}
	n, err = c.DiskCapacityBytes("")
	if err != nil || n != 1024 {
		t.Fatalf("first cap %d err=%v", n, err)
	}
	if _, err := c.DiskCapacityBytes("missing.vmdk"); err == nil {
		t.Fatal("expected missing disk")
	}

	n, err = testVM("[ds] vm/disk.vmdk", 1024, 0).DiskCapacityBytes("disk.vmdk")
	if err != nil || n != 1024 {
		t.Fatalf("basename cap %d err=%v", n, err)
	}
	got, err := testVM("[ds] vm/disk.vmdk", 1024, 0).ResolveDiskPath("disk.vmdk")
	if err != nil || got != "[ds] vm/disk.vmdk" {
		t.Fatalf("resolve basename %q %v", got, err)
	}
	got, err = testVM("[ds] vm/disk.vmdk", 1024, 0).ResolveDiskPath("  disk.vmdk  ")
	if err != nil || got != "[ds] vm/disk.vmdk" {
		t.Fatalf("resolve trimmed basename %q %v", got, err)
	}
	if _, err := testVM("[ds] vm/disk.vmdk", 1024, 0).ResolveDiskPath("missing.vmdk"); err == nil {
		t.Fatal("missing disk must not resolve")
	}
	c = testVM("[ds] vm/disk.vmdk", 1024, 0)
	if _, err := c.DiskCapacityBytes("[other] vm/disk.vmdk"); err == nil {
		t.Fatal("different datastore must not match")
	}

	c = testVM("[ds] vm/disk.vmdk", 0, 2)
	n, err = c.DiskCapacityBytes("")
	if err != nil || n != 2048 {
		t.Fatalf("kb cap %d err=%v", n, err)
	}

	empty := &Client{VM: mo.VirtualMachine{}}
	empty.VM.ManagedEntity.Name = "empty"
	empty.VM.Config = &types.VirtualMachineConfigInfo{}
	if _, err := empty.FirstDiskPath(); err == nil {
		t.Fatal("expected no disk")
	}
}

func TestLogoutNilClient(t *testing.T) {
	c := &Client{}
	if err := c.Logout(nil); err != nil {
		t.Fatal(err)
	}
}

func TestHostSystemNoRef(t *testing.T) {
	c := &Client{}
	if _, err := c.HostSystem(nil); err == nil {
		t.Fatal("expected no host")
	}
}

func TestDiskCapacityHelper(t *testing.T) {
	if got := diskCapacity(&types.VirtualDisk{CapacityInBytes: 10}); got != 10 {
		t.Fatal(got)
	}
	if got := diskCapacity(&types.VirtualDisk{CapacityInKB: 2}); got != 2048 {
		t.Fatal(got)
	}
	if got := diskCapacity(&types.VirtualDisk{}); got != 0 {
		t.Fatal(got)
	}
}

func TestPathBaseVariants(t *testing.T) {
	if got := pathBase("  disk.vmdk  "); got != "disk.vmdk" {
		t.Fatal(got)
	}
	if got := pathBase("[ds]disk.vmdk"); got != "disk.vmdk" {
		t.Fatal(got)
	}
}

func TestFirstDiskPathFromDevices(t *testing.T) {
	devs := []types.BaseVirtualDevice{
		&types.VirtualIDEController{},
		&types.VirtualDisk{VirtualDevice: types.VirtualDevice{
			Backing: diskBacking("[ds] snap.vmdk"),
		}},
	}
	path, err := firstDiskPathFromDevices(devs)
	if err != nil || path != "[ds] snap.vmdk" {
		t.Fatalf("%q %v", path, err)
	}
	if _, err := firstDiskPathFromDevices(nil); err == nil {
		t.Fatal("expected empty devices error")
	}
	got, ok, err := diskPathInDevices(devs, "snap.vmdk")
	if err != nil || !ok || got != "[ds] snap.vmdk" {
		t.Fatalf("in devices %q %v %v", got, ok, err)
	}
}

func TestNfcGetVmFilesXML(t *testing.T) {
	const body = `<?xml version="1.0"?>
<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/">
  <soapenv:Body>
    <NfcGetVmFilesResponse xmlns="urn:vim25">
      <returnval>
        <host>10.6.46.28</host>
        <port>902</port>
        <sessionId>abc-def</sessionId>
        <sslThumbprint>AA:BB</sslThumbprint>
        <serviceVersion>1</serviceVersion>
        <service>vpxa-nfc</service>
      </returnval>
    </NfcGetVmFilesResponse>
  </soapenv:Body>
</soapenv:Envelope>`
	var parsed nfcGetVmFilesResponse
	if err := xml.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatal(err)
	}
	rv := parsed.Body.Response.Returnval
	if rv.Host != "10.6.46.28" || rv.Port != "902" || rv.Service != "vpxa-nfc" || rv.SessionID != "abc-def" {
		t.Fatalf("%+v", rv)
	}
}

func TestNfcGetVmFilesFaultXML(t *testing.T) {
	const body = `<?xml version="1.0"?>
<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/">
  <soapenv:Body>
    <soapenv:Fault>
      <faultstring>NfcService disabled</faultstring>
    </soapenv:Fault>
  </soapenv:Body>
</soapenv:Envelope>`
	var parsed nfcGetVmFilesResponse
	if err := xml.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Body.Fault == nil || parsed.Body.Fault.Faultstring != "NfcService disabled" {
		t.Fatalf("fault %+v", parsed.Body.Fault)
	}
}

func TestNfcGetVmFilesMissingSession(t *testing.T) {
	const body = `<?xml version="1.0"?>
<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/">
  <soapenv:Body>
    <NfcGetVmFilesResponse xmlns="urn:vim25">
      <returnval>
        <host>10.6.46.28</host>
        <port>not-a-port</port>
        <sessionId></sessionId>
        <sslThumbprint>AA:BB</sslThumbprint>
        <service>vpxa-nfc</service>
      </returnval>
    </NfcGetVmFilesResponse>
  </soapenv:Body>
</soapenv:Envelope>`
	var parsed nfcGetVmFilesResponse
	if err := xml.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Body.Response.Returnval.SessionID != "" {
		t.Fatal("empty sessionId should stay empty")
	}
	if _, err := strconv.Atoi(parsed.Body.Response.Returnval.Port); err == nil {
		t.Fatal("non-numeric port must not parse")
	}
}
