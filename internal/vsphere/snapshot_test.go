package vsphere

import "testing"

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
	}
	for _, tc := range tests {
		if got := pathsMatch(tc.a, tc.b); got != tc.want {
			t.Fatalf("pathsMatch(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestPathBase(t *testing.T) {
	if got := pathBase("[datastore] folder/vm-disk.vmdk"); got != "vm-disk.vmdk" {
		t.Fatalf("pathBase = %q", got)
	}
}
