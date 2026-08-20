package nfc

import "strings"

// ParseVM splits an nbdkit-style vm= value into name, uuid, or moref.
//
// Unprefixed values are always display names. A string with four '-' characters
// is still a name (RHEL guests, MTV clone-of-clone, BIOS-looking labels).
// Only an explicit uuid= or moref= prefix selects those lookups.
func ParseVM(vm string) (name, uuid, moref string) {
	vm = strings.TrimSpace(vm)
	if vm == "" {
		return "", "", ""
	}
	lower := strings.ToLower(vm)
	switch {
	case strings.HasPrefix(lower, "moref="):
		return "", "", strings.TrimSpace(vm[len("moref="):])
	case strings.HasPrefix(lower, "uuid="):
		return "", strings.TrimSpace(vm[len("uuid="):]), ""
	default:
		return vm, "", ""
	}
}
