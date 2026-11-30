package volume

import "golang.org/x/sys/unix"

// mountPoint returns the mount point of the filesystem holding path, or path
// itself when it cannot be determined.
func mountPoint(path string) string {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return path
	}
	if mp := unix.ByteSliceToString(st.Mntonname[:]); mp != "" {
		return mp
	}
	return path
}
