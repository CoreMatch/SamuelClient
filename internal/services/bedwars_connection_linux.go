package services

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// processConnection detects a connection owned by this child, in its network
// namespace. A closed or unidentifiable socket cannot be used as evidence.
func processConnection(p *bedWarsProcess) (connected, hasSockets bool, err error) {
	if len(p.targets) == 0 {
		return false, false, fmt.Errorf("the proxy address could not be resolved")
	}
	proc := filepath.Join("/proc", strconv.Itoa(p.process.Pid))
	entries, err := os.ReadDir(filepath.Join(proc, "fd"))
	if err != nil {
		return false, false, err
	}
	inodes := make(map[string]bool)
	for _, entry := range entries {
		link, err := os.Readlink(filepath.Join(proc, "fd", entry.Name()))
		if err != nil && !os.IsNotExist(err) {
			return false, false, err
		}
		if strings.HasPrefix(link, "socket:[") {
			inodes[strings.TrimSuffix(strings.TrimPrefix(link, "socket:["), "]")] = true
		}
	}
	for _, name := range []string{"tcp", "tcp6"} {
		raw, err := os.ReadFile(filepath.Join(proc, "net", name))
		if name == "tcp6" && os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return false, false, err
		}
		for _, row := range strings.Split(string(raw), "\n") {
			fields := strings.Fields(row)
			if len(fields) < 10 || !inodes[fields[9]] {
				continue
			}
			// ESTABLISHED or an outbound connection in the middle of opening.
			if fields[3] != "01" && fields[3] != "02" && fields[3] != "03" {
				continue
			}
			hasSockets = true
			address, port, ok := decodeProcPeer(fields[2])
			if !ok || port != p.port || fields[3] != "01" {
				continue
			}
			for _, target := range p.targets {
				if target.Unmap() == address.Unmap() {
					return true, true, nil
				}
			}
		}
	}
	return false, hasSockets, nil
}

func decodeProcPeer(peer string) (netip.Addr, int, bool) {
	host, portText, ok := strings.Cut(peer, ":")
	if !ok {
		return netip.Addr{}, 0, false
	}
	bytes, err := hex.DecodeString(host)
	if err != nil || len(bytes) != 4 && len(bytes) != 16 {
		return netip.Addr{}, 0, false
	}
	for i := 0; i < len(bytes); i += 4 {
		binary.NativeEndian.PutUint32(bytes[i:i+4], binary.BigEndian.Uint32(bytes[i:i+4]))
	}
	address, ok := netip.AddrFromSlice(bytes)
	port, err := strconv.ParseUint(portText, 16, 16)
	return address, int(port), ok && err == nil
}
