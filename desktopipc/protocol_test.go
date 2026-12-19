package desktopipc

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeHost struct {
	calls  atomic.Int32
	closed chan struct{}
}

func (*fakeHost) Subject() (string, error)                     { return "owner", nil }
func (*fakeHost) Open(context.Context, string) (string, error) { return "lease", nil }
func (*fakeHost) Renew(context.Context, string, string) error  { return nil }
func (h *fakeHost) Close(context.Context, string, string)      { close(h.closed) }
func (h *fakeHost) Acquire(context.Context, string, string) (Grant, error) {
	h.calls.Add(1)
	return Grant{"token", time.Now().UTC().Add(time.Minute), "owner"}, nil
}
func (*fakeHost) MinecraftProfile(_ context.Context, owner string) (Profile, error) {
	if owner != "owner" {
		return Profile{}, ErrMissing
	}
	return Profile{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "Alice"}, nil
}
func (*fakeHost) Handoff(_ context.Context, owner string, data []byte) (string, error) {
	if owner != "owner" || string(data) != "{}" {
		return "", ErrAssignment
	}
	return "id", nil
}

func TestSession(t *testing.T) {
	h := &fakeHost{closed: make(chan struct{})}
	s := &Server{host: h}
	server, client := net.Pipe()
	defer server.Close()
	go s.serve(server)
	c, err := handshake(client)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if g, err := c.Acquire(t.Context()); err != nil || g.Token != "token" {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if h.calls.Load() != 1 {
		t.Fatal("duplicate token exchange")
	}
	if _, err = c.Reacquire(t.Context()); err != nil || h.calls.Load() != 2 {
		t.Fatal("explicit expiry must bypass cached grant", err)
	}
	if p, err := c.MinecraftProfile(t.Context()); err != nil || p.ID != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || p.Name != "Alice" {
		t.Fatal("selected profile", p, err)
	}
	if err = c.Handoff(t.Context(), "id", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err = c.Handoff(t.Context(), "id", []byte("[]")); err != ErrAssignment {
		t.Fatal(err)
	}
	s.Invalidate()
	for _, done := range []<-chan struct{}{c.Context().Done(), h.closed} {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("disconnect timeout")
		}
	}
	if _, err = c.Acquire(t.Context()); err == nil {
		t.Fatal("stale grant")
	}
}

type profileErrorHost struct {
	*fakeHost
	err error
}

func (h profileErrorHost) MinecraftProfile(context.Context, string) (Profile, error) {
	return Profile{}, h.err
}

func TestProfileErrorsKeepSessionAlive(t *testing.T) {
	for _, want := range []error{ErrProfile, ErrProfileUnavailable} {
		h := &fakeHost{closed: make(chan struct{})}
		s := &Server{host: profileErrorHost{fakeHost: h, err: want}}
		server, clientConn := net.Pipe()
		go s.serve(server)
		c, err := handshake(clientConn)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = c.MinecraftProfile(t.Context()); !errors.Is(err, want) {
			t.Fatalf("error = %v, want %v", err, want)
		}
		if _, err = c.Acquire(t.Context()); err != nil {
			t.Fatalf("session closed after recoverable profile error: %v", err)
		}
		c.Close()
		server.Close()
	}
}

func TestRejectMalformedFrames(t *testing.T) {
	for _, raw := range []string{
		`{"version":1,"id":1,"op":"hello","op":"hello"}`,
		`{"version":1,"id":1,"op":"hello","scope":"arena.play"}`,
		`{"version":1,"id":1,"op":"unknown"}`,
		`{"version":2,"id":1,"op":"hello"}`,
		`{"version":1,"id":1,"op":"hello","subject":"forged"}`,
		`{"version":1,"id":1,"op":"hello","profile":{"id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","name":"Alice"}}`,
		string(make([]byte, 65537)),
	} {
		r := bytes.NewReader(append(binary.BigEndian.AppendUint32(nil, uint32(len(raw))), raw...))
		if f, err := read(r); err == nil && request(f) {
			t.Fatal("accepted invalid frame")
		}
	}
}
