package vsphere

import (
	"strconv"
	"testing"

	"github.com/vmware/govmomi/vim25/types"
)

func TestPathsMatch(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"[ds] vm/disk.vmdk", "[ds] vm/disk.vmdk", true},
		{"[ds] vm/disk-000001.vmdk", "disk-000001.vmdk", true},
		{"[ds] vm/disk.vmdk", "disk.vmdk", true},
		// Two disks can share a filename on different datastores.
		{"[ds] vm/disk.vmdk", "[other] vm/disk.vmdk", false},
		{"[Datastore1] vm/disk.vmdk", "[datastore1] vm/disk.vmdk", true},
		{"[ds] vm/disk-a.vmdk", "[ds] vm/disk-b.vmdk", false},
		{"disk.vmdk", "disk.vmdk", true},
		// Two disks can share a filename in different folders.
		{"[ds] db_1/db.vmdk", "[ds] db/db.vmdk", false},
		{"[ds] db_1/db.vmdk", "db/db.vmdk", false},
		{"[ds] db/db.vmdk", "db/db.vmdk", true},
		{"[ds]db/db.vmdk", "[DS] db/db.vmdk", true},
	}
	for _, tc := range tests {
		if got := pathsMatch(tc.a, tc.b); got != tc.want {
			t.Fatalf("pathsMatch(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// sameNameDevices has two disks with the same file name in different folders.
// Each has a snapshot, so the current file is a delta of the base file.
func sameNameDevices(delta bool) []types.BaseVirtualDevice {
	var devices []types.BaseVirtualDevice
	for i, dir := range []string{"db_1", "db"} {
		backing := diskBacking("[ds] " + dir + "/db.vmdk")
		if delta {
			backing = diskBacking("[ds] " + dir + "/db-000001.vmdk")
			backing.Parent = diskBacking("[ds] " + dir + "/db.vmdk")
		}
		disk := &types.VirtualDisk{CapacityInBytes: int64(i+1) * 1024, DiskObjectId: "1-200" + strconv.Itoa(i)}
		disk.Backing = backing
		devices = append(devices, disk)
	}
	return devices
}

func TestSameFileNameInDifferentFolders(t *testing.T) {
	c := testVM("", 0, 0)
	c.VM.Config.Hardware.Device = sameNameDevices(false)
	for i, want := range []string{"[ds] db_1/db.vmdk", "[ds] db/db.vmdk"} {
		got, err := c.ResolveDiskPath(want)
		if err != nil || got != want {
			t.Fatalf("ResolveDiskPath(%q) = %q, %v", want, got, err)
		}
		if n, err := c.DiskCapacityBytes(want); err != nil || n != int64(i+1)*1024 {
			t.Fatalf("DiskCapacityBytes(%q) = %d, %v", want, n, err)
		}
	}
	if got, err := c.ResolveDiskPath("db.vmdk"); err == nil {
		t.Fatalf("ambiguous name resolved to %q", got)
	}
	if got, err := c.ResolveDiskPath("[ds] db_2/db.vmdk"); err == nil {
		t.Fatalf("disk in another folder resolved to %q", got)
	}
}

func TestDiskObjectIDSameFileName(t *testing.T) {
	c := testVM("", 0, 0)
	c.VM.Config.Hardware.Device = sameNameDevices(true)
	for path, want := range map[string]string{
		"[ds] db_1/db.vmdk":      "1-2000",
		"[ds] db/db.vmdk":        "1-2001",
		"[ds] db/db-000001.vmdk": "1-2001",
	} {
		if got, err := c.diskObjectIDForPath(path); err != nil || got != want {
			t.Fatalf("diskObjectIDForPath(%q) = %q, %v, want %q", path, got, err, want)
		}
	}
	if got, err := c.diskObjectIDForPath("db.vmdk"); err == nil {
		t.Fatalf("ambiguous name gave %q", got)
	}
}

func TestMatchPathPrefersIdentical(t *testing.T) {
	paths := []string{"[ds] a/disk.vmdk", "[ds] b/disk.vmdk", "[ds] disk.vmdk"}
	if i, err := matchPath(paths, "[ds] disk.vmdk"); err != nil || i != 2 {
		t.Fatalf("matchPath = %d, %v", i, err)
	}
}

func TestPathBase(t *testing.T) {
	if got := pathBase("[datastore] folder/vm-disk.vmdk"); got != "vm-disk.vmdk" {
		t.Fatalf("pathBase = %q", got)
	}
}
