//go:build !windows

package platform

import "syscall"

func detachedHelperSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{}
}
