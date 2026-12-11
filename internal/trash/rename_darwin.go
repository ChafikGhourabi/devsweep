//go:build darwin

package trash

import "golang.org/x/sys/unix"

// renameExcl renames old to new, failing with EEXIST if new exists.
func renameExcl(oldp, newp string) error {
	return unix.RenamexNp(oldp, newp, unix.RENAME_EXCL)
}
