package desktopipc

import (
	"context"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

func loginID(pid string) (string, error) {
	data, err := os.ReadFile("/proc/" + pid + "/sessionid")
	id := strings.TrimSpace(string(data))
	n, parseErr := strconv.ParseUint(id, 10, 32)
	if err != nil || parseErr != nil || n == 4294967295 {
		return "", ErrTrust
	}
	return id, nil
}

func endpoint() (string, error) {
	id, err := loginID("self")
	if err != nil {
		return "", err
	}
	dir := fmt.Sprintf("/run/user/%d", os.Getuid())
	var stat unix.Stat_t
	if unix.Lstat(dir, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFDIR || stat.Mode&077 != 0 || int(stat.Uid) != os.Getuid() {
		return "", ErrTrust
	}
	return dir + "/samuel-" + Channel + "-" + id + ".sock", nil
}

type listener struct {
	*net.UnixListener
	lock *os.File
	once sync.Once
}

func (l *listener) Close() error {
	var err error
	l.once.Do(func() { err = l.UnixListener.Close(); l.lock.Close() })
	return err
}

func Listen() (net.Listener, error) {
	path, err := endpoint()
	if err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		lock.Close()
		return nil, err
	}
	if info, e := os.Lstat(path); e == nil && info.Mode()&os.ModeSocket != 0 {
		os.Remove(path)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		lock.Close()
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		l.Close()
		lock.Close()
		return nil, err
	}
	return &listener{UnixListener: l, lock: lock}, nil
}

func dial(ctx context.Context) (net.Conn, error) {
	path, err := endpoint()
	if err != nil {
		return nil, err
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", path)
}

func authenticate(c net.Conn, expected string) error {
	conn, ok := c.(*net.UnixConn)
	if !ok {
		return ErrTrust
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return ErrTrust
	}
	var peer *unix.Ucred
	pidfd := -1
	if err = raw.Control(func(fd uintptr) {
		peer, _ = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if peer != nil && int(peer.Uid) == os.Getuid() {
			if p, e := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_PEERPIDFD); e == nil {
				pidfd = p
			}
		}
	}); err != nil || pidfd < 0 {
		return ErrTrust
	}
	defer unix.Close(pidfd)
	pid := strconv.Itoa(int(peer.Pid))
	ours, e := loginID("self")
	theirs, e2 := loginID(pid)
	if e != nil || e2 != nil || ours != theirs {
		return ErrTrust
	}
	path := "/proc/" + pid + "/exe"
	f, err := os.Open(path)
	if err != nil {
		return ErrTrust
	}
	defer f.Close()
	if _, err = Verify(f, expected); err != nil {
		return err
	}
	alive := func() bool {
		n, e := unix.Poll([]unix.PollFd{{Fd: int32(pidfd), Events: unix.POLLIN}}, 0)
		original, e1 := f.Stat()
		now, e2 := os.Stat(path)
		return n == 0 && e == nil && e1 == nil && e2 == nil && os.SameFile(original, now)
	}
	if !alive() {
		return ErrTrust
	}
	// A fork inheriting a socket must not keep the original peer alive.
	held, e := unix.FcntlInt(uintptr(pidfd), unix.F_DUPFD_CLOEXEC, 0)
	if e != nil {
		return ErrTrust
	}
	go func() {
		defer unix.Close(held)
		for {
			if _, e := conn.SyscallConn(); e != nil {
				return
			}
			if e := raw.Control(func(uintptr) {}); e != nil {
				return
			}
			n, err := unix.Poll([]unix.PollFd{{Fd: int32(held), Events: unix.POLLIN}}, int(time.Second/time.Millisecond))
			if err == unix.EINTR {
				continue
			}
			if err != nil || n != 0 {
				c.Close()
				return
			}
		}
	}()
	return nil
}
