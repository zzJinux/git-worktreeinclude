//go:build darwin

package engine

import "golang.org/x/sys/unix"

func cloneFile(srcPath, dstPath string) error {
	return unix.Clonefile(srcPath, dstPath, unix.CLONE_NOFOLLOW|unix.CLONE_NOOWNERCOPY)
}
