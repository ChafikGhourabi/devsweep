package trash

import (
	"errors"
	"os"
	"syscall"
)

// renameNoReplace is the default rename hook: a kernel-level no-clobber
// rename (renameat2 RENAME_NOREPLACE on linux, renamex_np RENAME_EXCL on
// darwin). Where the filesystem or OS does not support it (EINVAL, ENOTSUP,
// ENOSYS) it falls back to an Lstat check followed by os.Rename; that fallback
// has a window in which a path created between the two calls is overwritten.
func renameNoReplace(oldp, newp string) error {
	err := renameExcl(oldp, newp)
	if err == nil {
		return nil
	}
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.ENOSYS) {
		if _, lerr := os.Lstat(newp); lerr == nil {
			return &os.LinkError{Op: "rename", Old: oldp, New: newp, Err: syscall.EEXIST}
		}
		return os.Rename(oldp, newp)
	}
	return &os.LinkError{Op: "rename", Old: oldp, New: newp, Err: err}
}
