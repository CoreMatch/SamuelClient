//go:build !linux

package rw

import (
	"errors"
	"os"
)

var errRunning = errors.New("Rusted Warfare requires Linux x86-64")

func (*Workspace) acquire() (*os.File, error) { return nil, errRunning }
func (*Workspace) gameRunning() bool          { return false }
