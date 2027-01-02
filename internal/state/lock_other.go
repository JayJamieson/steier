// SPDX-License-Identifier: MIT

//go:build !unix

package state

import (
	"errors"
	"os"
)

func flock(f *os.File) error {
	return errors.New("stage locks need a unix system")
}

func lockWait(f *os.File) error {
	return errors.New("state files need a unix system")
}
