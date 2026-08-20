package nfc

import "testing"

func TestParseVM(t *testing.T) {
	tests := []struct {
		in                string
		name, uuid, moref string
	}{
		{"my-vm", "my-vm", "", ""},
		{"moref=vm-16", "", "", "vm-16"},
		{"uuid=aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", ""},
		// Bare UUID-shaped strings are VM names. Names routinely have 4+ dashes
		// (RHEL guests, MTV clone-of-clone, BIOS-looking display names).
		{"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "", ""},
		{"rhel-9-guest", "rhel-9-guest", "", ""},
		{"clone-of-clone-of-ameen-RHEL9", "clone-of-clone-of-ameen-RHEL9", "", ""},
		{"copy-of-copy-of-test-vm-184", "copy-of-copy-of-test-vm-184", "", ""},
		{"Windows Server 2019", "Windows Server 2019", "", ""},
		{" moref=vm-16 ", "", "", "vm-16"},
		{"", "", "", ""},
		// moref without prefix is a name (ESXi moref is often just "2").
		{"vm-184", "vm-184", "", ""},
		{"2", "2", "", ""},
		{"moref=2", "", "", "2"},
		{"moref= vm-16", "", "", "vm-16"},
		{"MOREF=vm-16", "", "", "vm-16"},
		{"UUID=aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", ""},
		{"uuid=", "", "", ""},
		{"moref=", "", "", ""},
		{"uuid=not-a-uuid-but-explicit", "", "not-a-uuid-but-explicit", ""},
		{"name-with-moref=inside", "name-with-moref=inside", "", ""},
		{"uuid-like-but-not", "uuid-like-but-not", "", ""},
	}
	for _, tc := range tests {
		name, uuid, moref := ParseVM(tc.in)
		if name != tc.name || uuid != tc.uuid || moref != tc.moref {
			t.Fatalf("ParseVM(%q) = (%q, %q, %q), want (%q, %q, %q)",
				tc.in, name, uuid, moref, tc.name, tc.uuid, tc.moref)
		}
	}
}
