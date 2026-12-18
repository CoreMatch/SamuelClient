package desktopipc

import (
	"context"
	"net"
	"os"
	"runtime"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func identity(t windows.Token) (string, string, error) {
	user, err := t.GetTokenUser()
	if err != nil {
		return "", "", ErrTrust
	}
	groups, err := t.GetTokenGroups()
	if err != nil {
		return "", "", ErrTrust
	}
	for _, g := range groups.AllGroups() {
		if g.Attributes&windows.SE_GROUP_LOGON_ID == windows.SE_GROUP_LOGON_ID {
			return user.User.Sid.String(), g.Sid.String(), nil
		}
	}
	return "", "", ErrTrust
}

func endpoint() (string, string, error) {
	_, logon, err := identity(windows.GetCurrentProcessToken())
	return `\\.\pipe\samuel-` + Channel + "-" + logon, logon, err
}
func Listen() (net.Listener, error) {
	name, sid, err := endpoint()
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(name, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")", InputBufferSize: 65540, OutputBufferSize: 65540})
}
func dial(ctx context.Context) (net.Conn, error) {
	path, _, err := endpoint()
	if err != nil {
		return nil, err
	}
	return winio.DialPipeContext(ctx, path)
}
func authenticate(c net.Conn, expected string) error {
	raw, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return ErrTrust
	}
	defer runtime.KeepAlive(c)
	pipe := windows.Handle(raw.Fd())
	lookup := windows.GetNamedPipeClientProcessId
	if expected == Launcher {
		lookup = windows.GetNamedPipeServerProcessId
	}
	var pid uint32
	if lookup(pipe, &pid) != nil || pid == 0 {
		return ErrTrust
	}
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return ErrTrust
	}
	defer windows.CloseHandle(proc)
	var t windows.Token
	if windows.OpenProcessToken(proc, windows.TOKEN_QUERY, &t) != nil {
		return ErrTrust
	}
	defer t.Close()
	user, logon, err := identity(t)
	own, session, e := identity(windows.GetCurrentProcessToken())
	if err != nil || e != nil || user != own || session != logon {
		return ErrTrust
	}
	var path [32768]uint16
	size := uint32(len(path))
	if windows.QueryFullProcessImageName(proc, 0, &path[0], &size) != nil {
		return ErrTrust
	}
	h, err := windows.CreateFile(&path[0], windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return ErrTrust
	}
	f := os.NewFile(uintptr(h), windows.UTF16ToString(path[:size]))
	defer f.Close()
	var start, end, kernel, cpu windows.Filetime
	var stat windows.ByHandleFileInformation
	if windows.GetProcessTimes(proc, &start, &end, &kernel, &cpu) != nil || windows.GetFileInformationByHandle(h, &stat) != nil || stat.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || stat.LastWriteTime.Nanoseconds() > start.Nanoseconds() {
		return ErrTrust
	}
	if _, err = Verify(f, expected); err != nil {
		return err
	}
	var current uint32
	status, e := windows.WaitForSingleObject(proc, 0)
	if e != nil || status != uint32(windows.WAIT_TIMEOUT) || lookup(pipe, &current) != nil || current != pid {
		return ErrTrust
	}
	var held windows.Handle
	self := windows.CurrentProcess()
	if windows.DuplicateHandle(self, proc, self, &held, 0, false, windows.DUPLICATE_SAME_ACCESS) != nil {
		return ErrTrust
	}
	go func() {
		defer windows.CloseHandle(held)
		for {
			status, e := windows.WaitForSingleObject(held, uint32(time.Second/time.Millisecond))
			if e != nil || status != uint32(windows.WAIT_TIMEOUT) {
				c.Close()
				return
			}
			var check uint32
			if lookup(pipe, &check) != nil || check != pid {
				return
			}
		}
	}()
	return nil
}
