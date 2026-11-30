package volume

import "golang.org/x/sys/unix"

// statfs returns total, free (available to unprivileged users) and used bytes.
func statfs(path string) (total, free, used uint64, err error) {
	var st unix.Statfs_t
	if err = unix.Statfs(path, &st); err != nil {
		return 0, 0, 0, err
	}
	bsize := uint64(st.Bsize)
	total = uint64(st.Blocks) * bsize
	free = uint64(st.Bavail) * bsize
	if total > free {
		used = total - free
	}
	return total, free, used, nil
}
