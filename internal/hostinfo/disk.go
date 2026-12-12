package hostinfo

import (
	"os"
	"path/filepath"
	"syscall"
)

// Disk is the space on the filesystem that holds a directory.
type Disk struct {
	Free  uint64 `json:"free"`  // bytes available to this user
	Total uint64 `json:"total"` // bytes
}

// DiskSpace reads the space where dir is, or where its nearest existing parent
// is. It is false when no parent can be read.
func DiskSpace(dir string) (Disk, bool) {
	for ; ; dir = filepath.Dir(dir) {
		var s syscall.Statfs_t
		err := syscall.Statfs(dir, &s)
		if err == nil && s.Blocks > 0 {
			size := uint64(s.Bsize)
			return Disk{Free: uint64(s.Bavail) * size, Total: uint64(s.Blocks) * size}, true
		}
		if !os.IsNotExist(err) || dir == filepath.Dir(dir) {
			return Disk{}, false
		}
	}
}
