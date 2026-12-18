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
