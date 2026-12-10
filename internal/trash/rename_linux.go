//go:build linux

package trash

import "golang.org/x/sys/unix"

// renameExcl renames old to new, failing with EEXIST if new exists.
func renameExcl(oldp, newp string) error {
	return unix.Renameat2(unix.AT_FDCWD, oldp, unix.AT_FDCWD, newp, unix.RENAME_NOREPLACE)
}
