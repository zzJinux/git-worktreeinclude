//go:build !darwin && !linux

package engine

import "syscall"

func cloneFile(srcPath, dstPath string) error {
	return syscall.ENOTSUP
}
