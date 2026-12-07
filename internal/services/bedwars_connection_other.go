//go:build !linux

package services

import "errors"

func processConnection(_ *bedWarsProcess) (bool, bool, error) {
	return false, false, errors.New("Minecraft connection tracking is available on Linux")
}
