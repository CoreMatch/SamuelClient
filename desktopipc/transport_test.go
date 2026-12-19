package desktopipc

import (
	"context"
	"io"
	"os"
	"testing"
	"time"
)

// Exercise actual kernel identities in separately sealed development test
// binaries. Ordinary unit tests require neither signing keys nor a login bus.
func TestSignedTransport(t *testing.T) {
	if Channel != "development" || os.Getenv("HA_TEST_PEER") == "" {
		t.Skip("requires two sealed development binaries")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if os.Getenv("HA_TEST_PEER") == Launcher {
		l, err := Listen()
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		if second, err := Listen(); err == nil {
			second.Close()
			t.Fatal("duplicate owner")
		}
		go func() { <-ctx.Done(); l.Close() }()
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err = authenticate(c, Arena); err != nil {
			t.Fatal(err)
		}
		if _, err = c.Write([]byte("ok")); err != nil {
			t.Fatal(err)
		}
		var buf [2]byte
		if _, err = io.ReadFull(c, buf[:]); err != nil || string(buf[:]) != "ok" {
			t.Fatal(err)
		}
		return
	}
	c, err := dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = authenticate(c, Launcher); err != nil {
		t.Fatal(err)
	}
	var buf [2]byte
	if _, err = io.ReadFull(c, buf[:]); err != nil || string(buf[:]) != "ok" {
		t.Fatal(err)
	}
	c.Write(buf[:])
}

// Terminate without shutdown so a successful disconnect requires kernel EOF.
type dyingHost struct{ *fakeHost }

func (h dyingHost) Acquire(ctx context.Context, owner, lease string) (Grant, error) {
	if h.calls.Load() != 0 {
		os.Exit(42)
	}
	return h.fakeHost.Acquire(ctx, owner, lease)
}
func (dyingHost) Handoff(context.Context, string, []byte) (string, error) {
	os.Exit(42)
	return "", ErrAssignment
}

func TestSignedDisconnect(t *testing.T) {
	if Channel != "development" || os.Getenv("HA_TEST_PEER") == "" {
		t.Skip("requires signed pair")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	if os.Getenv("HA_TEST_PEER") == Launcher {
		server, err := Start(dyingHost{&fakeHost{closed: make(chan struct{})}})
		if err != nil {
			t.Fatal(err)
		}
		defer server.Shutdown()
		if err := os.WriteFile(os.Getenv("HA_START_MARKER"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		<-ctx.Done()
		t.Fatal("no in-flight operation")
	}
	c, err := Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for range 2 {
		g, err := c.Acquire(ctx)
		if err != nil || g.Subject != "owner" || g.Token != "token" {
			t.Fatal("cache", err)
		}
	}
	start := time.Now()
	if os.Getenv("HA_PENDING_OP") == handoff {
		err = c.Handoff(ctx, "id", []byte("{}"))
	} else {
		_, err = c.Reacquire(ctx)
	}
	if err != ErrMissing || c.Context().Err() == nil || time.Since(start) > 2*time.Second {
		t.Fatal("failed to disconnect on EOF", err)
	}
	if _, err = c.Acquire(ctx); err == nil {
		t.Fatal("stale grant")
	}
}
