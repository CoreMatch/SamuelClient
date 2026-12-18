//go:build linux || darwin

package session

import (
	"os"
	"syscall"
)

func private(path string, dir bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if stat.Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0077 != 0 {
		return os.ErrPermission
	}
	if dir && info.IsDir() {
		return nil
	}
	if !dir && info.Mode().IsRegular() && stat.Nlink == 1 {
		return nil
	}
	return os.ErrPermission
}

func lockExclusive(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
