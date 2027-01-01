// SPDX-License-Identifier: MIT

package main

import (
	"syscall"
	"unsafe"
)

// isTTY asks the terminal driver, because a mode check also matches
// /dev/null, which is a character device too.
func isTTY(fd uintptr) bool {
	var t syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TCGETS, uintptr(unsafe.Pointer(&t)))
	return errno == 0
}
