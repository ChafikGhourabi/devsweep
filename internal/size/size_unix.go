//go:build unix

package size

import (
	"io/fs"
	"syscall"
)

// statInfo extracts allocated bytes, device, inode and link count from fi.
// ok is false when the platform stat data is unavailable.
func statInfo(fi fs.FileInfo) (bytes int64, dev, ino, nlink uint64, ok bool) {
	st, isStat := fi.Sys().(*syscall.Stat_t)
	if !isStat {
		return fi.Size(), 0, 0, 1, false
	}
	return int64(st.Blocks) * 512, uint64(st.Dev), uint64(st.Ino), uint64(st.Nlink), true
}

// Device returns the device id of fi. ok is false when the platform stat data
// is unavailable.
func Device(fi fs.FileInfo) (dev uint64, ok bool) {
	st, isStat := fi.Sys().(*syscall.Stat_t)
	if !isStat {
		return 0, false
	}
	return uint64(st.Dev), true
}
