// SPDX-License-Identifier: MIT

//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package main

// isTTY reports false where steier cannot ask, so commands never prompt.
func isTTY(fd uintptr) bool { return false }
