//go:build !linux && !darwin

package trash

import "syscall"

func renameExcl(string, string) error { return syscall.ENOSYS }
