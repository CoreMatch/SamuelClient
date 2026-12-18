package services

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"time"
)

type BedWarsLaunch struct {
	SessionActive func() bool
	GroupID       int64
	Expires       time.Time
}

type bedWarsProcess struct {
	process        *os.Process
	done           chan struct{}
	targets        []netip.Addr
	port           int
	seenConnection bool
	groupID        int64
}

func (l *LauncherService) prepareBedWarsProcess(key string, match BedWarsLaunch) error {
	if !match.Expires.After(time.Now()) {
		return fmt.Errorf("the BedWars join request expired; use rejoin in again")
	}
	previous := l.bedWarsGames[key]
	if previous == nil {
		return nil
	}
	select {
	case <-previous.done:
		delete(l.bedWarsGames, key)
		return nil
	default:
	}
	if previous.groupID != match.GroupID {
		return fmt.Errorf("a different Minecraft match is still running; connect in Minecraft or close it first")
	}
	connected, hasSockets, err := processConnection(previous)
	if err != nil || !previous.seenConnection || connected || hasSockets {
		return fmt.Errorf("could not confirm that Minecraft disconnected; reconnect in Minecraft or close it first")
	}
	if err := previous.process.Signal(os.Interrupt); err != nil {
		select {
		case <-previous.done:
			return nil
		default:
			return fmt.Errorf("could not stop the disconnected Minecraft instance: %w", err)
		}
	}
	select {
	case <-previous.done:
		return nil
	case <-time.After(5 * time.Second):
		return fmt.Errorf("Minecraft did not exit; close it before trying again")
	}
}

func (l *LauncherService) watchBedWarsConnection(p *bedWarsProcess) {
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-ticker.C:
			connected, _, err := processConnection(p)
			if err == nil && connected {
				l.bedWarsMu.Lock()
				p.seenConnection = true
				l.bedWarsMu.Unlock()
				return
			}
		}
	}
}

func bedWarsTargetAddresses(host string) []netip.Addr {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	addresses, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	return addresses
}

// BedWarsJava selects an already installed runtime for the exact assigned client.
func (l *LauncherService) BedWarsJava(gameDir, versionID string, candidates []string) (string, error) {
	version, err := l.loadVersionJSON(versionID, gameDir)
	if err != nil {
		return "", err
	}
	major := version.JavaVersion.MajorVersion
	if major == 0 && version.InheritsFrom != "" {
		parent, err := l.loadVersionJSON(version.InheritsFrom, gameDir)
		if err != nil {
			return "", err
		}
		major = parent.JavaVersion.MajorVersion
	}
	if major == 0 {
		major = 8
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for _, path := range append(candidates, l.GetJavaPath()) {
		if path != "" && matchesJavaMajor(ctx, path, major) {
			return path, nil
		}
	}
	return "", fmt.Errorf("Minecraft %s needs Java %d; add a compatible runtime in Samuel Client", versionID, major)
}
