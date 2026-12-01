//go:build linux || darwin

package volume

import (
	"syscall"
)

// list returns the root filesystem. Enumerating every mount would mean
// parsing /proc/mounts and filtering a dozen pseudo filesystems, which is a
// lot of special cases for a tool whose home is Windows.
func list() []Volume {
	v, err := usage("/")
	if err != nil {
		return nil
	}
	v.Label = "root"
	return []Volume{v}
}

func usage(path string) (Volume, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return Volume{}, err
	}

	bs := uint64(st.Bsize)
	total := st.Blocks * bs
	// Bavail, not Bfree: the reserved blocks are not space anyone can use.
	free := st.Bavail * bs

	return Volume{Path: path, Total: total, Free: free, Used: total - free}, nil
}
