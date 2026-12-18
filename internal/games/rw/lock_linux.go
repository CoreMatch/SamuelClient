package rw

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

var errRunning = errors.New("游戏已在运行。")

// Linux flock follows the open file description. The game inherits the file
// and retains the lock if the user closes and restarts the desktop client.
func (a *Workspace) acquire() (*os.File, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	base := filepath.Join(dir, "rw-launcher")
	if os.MkdirAll(base, 0700) != nil {
		return nil, errors.New("无法创建启动器配置目录。")
	}
	f, err := os.OpenFile(filepath.Join(base, "game.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errRunning
		}
		return nil, err
	}
	return f, nil
}
func (a *Workspace) gameRunning() bool {
	a.reap()
	if a.running != nil {
		return true
	}
	f, err := a.acquire()
	if err == nil {
		f.Close()
	}
	return errors.Is(err, errRunning)
}
