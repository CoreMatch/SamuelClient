package game

import (
	"errors"
	"os"
	"os/exec"
)

var errNotReady = errors.New("在线验证失败或注入器未就绪，请检查服务和游戏版本。")

type GameProcess struct {
	done chan struct{}
	err  error
}

func (p *GameProcess) Done() <-chan struct{} { return p.done }

// Wait may be called more than once. Only the process owner reaps the child.
func (p *GameProcess) Wait() error {
	<-p.done
	return p.err
}

func trackProcess(cmd *exec.Cmd) *GameProcess {
	p := &GameProcess{done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	return p
}

func (i Installation) StartOriginal(lock *os.File) (*GameProcess, error) {
	cmd, err := i.OriginalCommand()
	if err != nil {
		return nil, err
	}
	cmd.ExtraFiles = []*os.File{lock}
	if err := cmd.Start(); err != nil {
		return nil, errors.New("无法运行原版启动脚本，请检查目录权限。")
	}
	return trackProcess(cmd), nil
}
