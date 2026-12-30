package vsphere

import (
	"context"
	"fmt"
	"strings"

	"github.com/vmware/govmomi/object"
	"github.com/vmware/govmomi/vim25/mo"
	"github.com/vmware/govmomi/vim25/types"
)

// ResolveSnapshot finds a snapshot by name, tree path, or moRef value.
func (c *Client) ResolveSnapshot(ctx context.Context, snapshot string) (types.ManagedObjectReference, error) {
	snapshot = strings.TrimSpace(snapshot)
	if snapshot == "" {
		return types.ManagedObjectReference{}, fmt.Errorf("snapshot name or moref required")
	}

	vm := object.NewVirtualMachine(c.VimClient.Client, c.VMRef)
	ref, err := vm.FindSnapshot(ctx, snapshot)
	if err == nil {
		return *ref, nil
	}

	// Accept bare moRef (e.g. snapshot-42) like nbdkit-vddk snapshot= parameter.
	if strings.HasPrefix(snapshot, "snapshot-") || strings.HasPrefix(snapshot, "moref=") {
		moref := strings.TrimPrefix(snapshot, "moref=")
		snapRef := types.ManagedObjectReference{Type: "VirtualMachineSnapshot", Value: moref}
		var snap mo.VirtualMachineSnapshot
		if err := vm.Properties(ctx, snapRef, []string{"name"}, &snap); err == nil {
			return snapRef, nil
		}
	}

	return types.ManagedObjectReference{}, err
}

// SnapshotDiskPath returns the datastore path of a disk at the given snapshot.
// diskPath may be empty (first disk in snapshot), a current VM disk path, or an
// already snapshot-specific path.
func (c *Client) SnapshotDiskPath(ctx context.Context, snapshot, diskPath string) (string, error) {
	disk, _, err := c.snapshotDisk(ctx, snapshot, diskPath)
	if err != nil {
		return "", err
	}
	return diskPathFromBacking(disk.Backing), nil
}

// SnapshotDiskCapacityBytes returns capacity for diskPath at snapshot.
func (c *Client) SnapshotDiskCapacityBytes(ctx context.Context, snapshot, diskPath string) (int64, error) {
	disk, _, err := c.snapshotDisk(ctx, snapshot, diskPath)
	if err != nil {
		return 0, err
	}
	return diskCapacity(disk), nil
}

func (c *Client) snapshotDisk(ctx context.Context, snapshot, diskPath string) (*types.VirtualDisk, []types.BaseVirtualDevice, error) {
	snapRef, err := c.ResolveSnapshot(ctx, snapshot)
	if err != nil {
		return nil, nil, err
	}

	devices, err := c.snapshotDevices(ctx, snapRef)
	if err != nil {
		return nil, nil, err
	}

	diskPath = strings.TrimSpace(diskPath)
	if diskPath == "" {
		path, err := firstDiskPathFromDevices(devices)
		if err != nil {
			return nil, nil, err
		}
		diskPath = path
	} else if path, ok, err := diskPathInDevices(devices, diskPath); err != nil {
		return nil, nil, err
	} else if ok {
		diskPath = path
	} else {
		diskID, err := c.diskObjectIDForPath(diskPath)
		if err != nil {
			return nil, nil, err
		}
		for _, dev := range devices {
			disk, ok := dev.(*types.VirtualDisk)
			if !ok || disk.DiskObjectId != diskID {
				continue
			}
			if diskPathFromBacking(disk.Backing) == "" {
				return nil, nil, fmt.Errorf("snapshot disk %s has no backing path", diskID)
			}
			return disk, devices, nil
		}
		return nil, nil, fmt.Errorf("disk %q (id %s) not found in snapshot %s", diskPath, diskID, snapshot)
	}

	for _, dev := range devices {
		disk, ok := dev.(*types.VirtualDisk)
		if !ok {
			continue
		}
		if diskPathFromBacking(disk.Backing) == diskPath {
			return disk, devices, nil
		}
	}
	return nil, nil, fmt.Errorf("disk %q not found in snapshot %s", diskPath, snapshot)
}

// FirstSnapshotName returns a unique snapshot identifier (moRef value) for the
// first root snapshot, if any. Use NFC_SNAPSHOT with a snapshot name when
// the name is unique on the VM.
func (c *Client) FirstSnapshotName(ctx context.Context) (string, error) {
	var vm mo.VirtualMachine
	if err := object.NewVirtualMachine(c.VimClient.Client, c.VMRef).Properties(ctx, c.VMRef, []string{"snapshot"}, &vm); err != nil {
		return "", err
	}
	if vm.Snapshot == nil || len(vm.Snapshot.RootSnapshotList) == 0 {
		return "", fmt.Errorf("no snapshots on vm %q", c.VM.Name)
	}
	return vm.Snapshot.RootSnapshotList[0].Snapshot.Value, nil
}

func (c *Client) snapshotDevices(ctx context.Context, snapRef types.ManagedObjectReference) ([]types.BaseVirtualDevice, error) {
	var snapshot mo.VirtualMachineSnapshot
	vm := object.NewVirtualMachine(c.VimClient.Client, c.VMRef)
	if err := vm.Properties(ctx, snapRef, []string{"config.hardware.device"}, &snapshot); err != nil {
		return nil, fmt.Errorf("snapshot properties: %w", err)
	}
	return snapshot.Config.Hardware.Device, nil
}

func (c *Client) diskObjectIDForPath(diskPath string) (string, error) {
	var paths []string
	var disks []*types.VirtualDisk
	for _, dev := range c.VM.Config.Hardware.Device {
		disk, ok := dev.(*types.VirtualDisk)
		if !ok {
			continue
		}
		path := diskPathFromBacking(disk.Backing)
		if path == "" {
			continue
		}
		paths = append(paths, path)
		disks = append(disks, disk)
		if b, ok := disk.Backing.(*types.VirtualDiskFlatVer2BackingInfo); ok {
			for p := b.Parent; p != nil; p = p.Parent {
				paths = append(paths, p.FileName)
				disks = append(disks, disk)
			}
		}
	}
	i, err := matchPath(paths, diskPath)
	if err != nil {
		return "", err
	}
	if i < 0 {
		return "", fmt.Errorf("disk %q not found on vm %q", diskPath, c.VM.Name)
	}
	if disks[i].DiskObjectId == "" {
		return "", fmt.Errorf("disk %q has no DiskObjectId", diskPath)
	}
	return disks[i].DiskObjectId, nil
}

func firstDiskPathFromDevices(devices []types.BaseVirtualDevice) (string, error) {
	for _, dev := range devices {
		disk, ok := dev.(*types.VirtualDisk)
		if !ok || disk.Backing == nil {
			continue
		}
		if path := diskPathFromBacking(disk.Backing); path != "" {
			return path, nil
		}
	}
	return "", fmt.Errorf("no virtual disk found in snapshot")
}

func diskPathInDevices(devices []types.BaseVirtualDevice, diskPath string) (string, bool, error) {
	var paths []string
	for _, dev := range devices {
		disk, ok := dev.(*types.VirtualDisk)
		if !ok || disk.Backing == nil {
			continue
		}
		if path := diskPathFromBacking(disk.Backing); path != "" {
			paths = append(paths, path)
		}
	}
	i, err := matchPath(paths, diskPath)
	if err != nil || i < 0 {
		return "", false, err
	}
	return paths[i], true, nil
}

// matchPath returns the index of the path that diskPath refers to, or -1.
// An identical path wins. Otherwise diskPath must match only one of them.
func matchPath(paths []string, diskPath string) (int, error) {
	match, other := -1, -1
	for i, path := range paths {
		if path == diskPath {
			return i, nil
		}
		if !pathsMatch(path, diskPath) {
			continue
		}
		if match < 0 {
			match = i
		} else if paths[match] != path {
			other = i
		}
	}
	if other >= 0 {
		return -1, fmt.Errorf("disk %q matches both %q and %q, use the full datastore path", diskPath, paths[match], paths[other])
	}
	return match, nil
}

// pathsMatch reports whether b refers to the disk at datastore path a.
// The datastore and the folder are compared only when b has them.
func pathsMatch(a, b string) bool {
	if a == b {
		return true
	}
	da, db := datastoreName(a), datastoreName(b)
	if da != "" && db != "" && !strings.EqualFold(da, db) {
		return false
	}
	if fb := pathInDatastore(b); strings.Contains(fb, "/") {
		return pathInDatastore(a) == fb
	}
	return pathBase(a) == pathBase(b)
}

// pathInDatastore strips the "[datastore]" prefix.
func pathInDatastore(path string) string {
	if i := strings.Index(path, "]"); i >= 0 && datastoreName(path) != "" {
		path = path[i+1:]
	}
	return strings.TrimSpace(path)
}

func datastoreName(path string) string {
	path = strings.TrimSpace(path)
	if !strings.HasPrefix(path, "[") {
		return ""
	}
	i := strings.Index(path, "]")
	if i < 0 {
		return ""
	}
	return strings.TrimSpace(path[1:i])
}

func pathBase(path string) string {
	path = strings.TrimSpace(path)
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[i+1:]
	}
	if i := strings.LastIndex(path, "]"); i >= 0 {
		return strings.TrimSpace(path[i+1:])
	}
	return path
}

func diskCapacity(disk *types.VirtualDisk) int64 {
	if disk.CapacityInBytes > 0 {
		return disk.CapacityInBytes
	}
	if disk.CapacityInKB > 0 {
		return disk.CapacityInKB * 1024
	}
	return 0
}
