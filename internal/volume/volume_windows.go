//go:build windows

package volume

import (
	"fmt"
	"sort"
	"syscall"
	"unsafe"
)

// Called through LazyDLL rather than golang.org/x/sys/windows, which would
// be the one dependency in the module for three calls that are a dozen lines
// each.
var (
	kernel32              = syscall.NewLazyDLL("kernel32.dll")
	procGetLogicalDrives  = kernel32.NewProc("GetLogicalDrives")
	procGetDriveTypeW     = kernel32.NewProc("GetDriveTypeW")
	procGetDiskFreeSpaceW = kernel32.NewProc("GetDiskFreeSpaceExW")
	procGetVolumeInfoW    = kernel32.NewProc("GetVolumeInformationW")
)

// driveFixed is DRIVE_FIXED. Removable media, network shares and optical
// drives are left out: a scan of a mapped network drive measures somebody
// else's disk over the wire.
const driveFixed = 3

func list() []Volume {
	mask, _, _ := procGetLogicalDrives.Call()
	if mask == 0 {
		return nil
	}

	var out []Volume
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := fmt.Sprintf("%c:\\", 'A'+i)

		p, err := syscall.UTF16PtrFromString(root)
		if err != nil {
			continue
		}
		if t, _, _ := procGetDriveTypeW.Call(uintptr(unsafe.Pointer(p))); t != driveFixed {
			continue
		}

		v, err := usage(root)
		if err != nil {
			continue
		}
		v.Label = label(root)
		out = append(out, v)
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].Total > out[j].Total })
	return out
}

func usage(path string) (Volume, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return Volume{}, err
	}

	var freeToCaller, total, free uint64
	r, _, callErr := procGetDiskFreeSpaceW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&freeToCaller)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&free)),
	)
	if r == 0 {
		return Volume{}, fmt.Errorf("volume: %s: %w", path, callErr)
	}

	return Volume{
		Path:  path,
		Total: total,
		Free:  free,
		// Free rather than freeToCaller: with a quota in place the two
		// differ, and the question here is how full the disk is, not how
		// much more this account may write.
		Used: total - free,
	}, nil
}

// label reads the volume name, which is what makes a second drive
// recognisable as "Games" rather than as D:.
func label(root string) string {
	p, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return ""
	}

	buf := make([]uint16, 261)
	r, _, _ := procGetVolumeInfoW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		0, 0, 0, 0, 0,
	)
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}
