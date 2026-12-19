package desktopipc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const maxFrame = 64 << 10
const timeout = 5 * time.Second
const hello = "hello"
const acquire = "arena.acquire"
const rejected = "arena.expired"
const handoff = "minecraft.handoff"
const minecraftProfile = "minecraft.profile"
const disconnect = "disconnect"

var ErrAssignment = errors.New("对局信息已失效，请重新进入对局")
var ErrProfile = errors.New("请先在 SamuelClient 中选择 Minecraft 角色")
var ErrProfileUnavailable = errors.New("无法读取 SamuelClient 的 Minecraft 角色，请检查后重试")
var ErrProtocol = errors.New("本机连接异常，请更新两个客户端后重试")

type Grant struct {
	Token   string    `json:"token"`
	Expires time.Time `json:"expires"`
	Subject string    `json:"subject"`
}

// Profile is the non-secret Minecraft profile selected in SamuelClient.
type Profile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type frame struct {
	Version    int             `json:"version"`
	ID         uint64          `json:"id"`
	Operation  string          `json:"op"`
	Session    string          `json:"session,omitempty"`
	Generation uint64          `json:"generation,omitempty"`
	Subject    string          `json:"subject,omitempty"`
	Assignment json.RawMessage `json:"assignment,omitempty"`
	Delivery   string          `json:"delivery,omitempty"`
	Grant      *Grant          `json:"grant,omitempty"`
	Failure    string          `json:"error,omitempty"`
	Profile    *Profile        `json:"profile,omitempty"`
}

// Both peers emit the same canonical struct. Byte comparison also rejects
// repeated keys, case aliases, extra fields, and null optional fields.
// The assignment uses its own typed canonical decoder.
func Decode(body []byte, dst any) error {
	if !utf8.Valid(body) || json.Unmarshal(body, dst) != nil {
		return ErrProtocol
	}
	encoded, err := json.Marshal(dst)
	if err != nil || !bytes.Equal(encoded, body) {
		return ErrProtocol
	}
	return nil
}
func read(r io.Reader) (frame, error) {
	var size uint32
	if err := binary.Read(r, binary.BigEndian, &size); err != nil {
		return frame{}, err
	}
	if size == 0 || size > maxFrame {
		return frame{}, ErrProtocol
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(r, body); err != nil {
		return frame{}, err
	}
	var f frame
	if Decode(body, &f) != nil || f.ID == 0 {
		return frame{}, ErrProtocol
	}
	if f.Version != 1 {
		return frame{}, ErrVersion
	}
	return f, nil
}
func write(c net.Conn, f frame) error {
	data, err := json.Marshal(f)
	if err != nil || len(data) > maxFrame {
		return ErrProtocol
	}
	if err = c.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	_, err = io.Copy(c, bytes.NewReader(append(binary.BigEndian.AppendUint32(nil, uint32(len(data))), data...)))
	return err
}

type Host interface {
	Subject() (string, error)
	Open(context.Context, string) (string, error)
	Renew(context.Context, string, string) error
	Close(context.Context, string, string)
	Acquire(context.Context, string, string) (Grant, error)
	MinecraftProfile(context.Context, string) (Profile, error)
	Handoff(context.Context, string, []byte) (string, error)
}

type Server struct {
	host       Host
	listener   net.Listener
	mu         sync.Mutex
	active     context.CancelFunc
	generation uint64
	stopped    bool
	wg         sync.WaitGroup
}

func Start(h Host) (*Server, error) {
	l, err := Listen()
	if err != nil {
		return nil, err
	}
	s := &Server{host: h, listener: l}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		slots := make(chan struct{}, 4)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
				s.wg.Add(1)
				go func() {
					defer s.wg.Done()
					defer func() { <-slots }()
					defer c.Close()
					c.SetDeadline(time.Now().Add(timeout))
					if authenticate(c, Arena) == nil {
						s.serve(c)
					}
				}()
			default:
				c.Close()
			}
		}
	}()
	return s, nil
}

func (s *Server) Invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generation++
	if s.active != nil {
		s.active()
		s.active = nil
	}
}
func (s *Server) Shutdown() {
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
	s.listener.Close()
	s.Invalidate()
	s.wg.Wait()
}
func (s *Server) serve(c net.Conn) {
	s.mu.Lock()
	generation := s.generation
	s.mu.Unlock()
	first, err := read(c)
	if err != nil || first.ID != 1 || first.Operation != hello || first.Session != "" || first.Generation != 0 || !request(first) {
		return
	}
	subject, err := s.host.Subject()
	if err != nil || subject == "" {
		first.Failure = "login"
		if errors.Is(err, ErrStorage) {
			first.Failure = "storage"
		}
		write(c, first)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.mu.Lock()
	if generation != s.generation || s.stopped {
		s.mu.Unlock()
		return
	}
	if s.active != nil {
		s.active()
	}
	s.active = cancel
	s.generation++
	first.Generation = s.generation
	s.mu.Unlock()
	context.AfterFunc(ctx, func() { c.Close() })
	var random [24]byte
	rand.Read(random[:])
	first.Session = hex.EncodeToString(random[:])
	first.Subject = subject
	if write(c, first) != nil {
		return
	}
	c.SetDeadline(time.Time{})
	incoming := make(chan frame)
	go func() {
		defer cancel()
		for seq := uint64(2); ; seq++ {
			f, err := read(c)
			if err != nil || !request(f) || f.ID != seq || f.Session != first.Session || f.Generation != first.Generation || f.Operation == hello || f.Operation == disconnect {
				return
			}
			select {
			case incoming <- f:
			case <-ctx.Done():
				return
			}
		}
	}()
	lease, err := s.host.Open(ctx, subject)
	if err != nil || lease == "" {
		return
	}
	defer func() {
		cancel()
		cleanup, stop := context.WithTimeout(context.Background(), timeout)
		defer stop()
		s.host.Close(cleanup, subject, lease)
	}()
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if s.host.Renew(ctx, subject, lease) != nil {
					cancel()
					return
				}
			}
		}
	}()
	var cached Grant
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-incoming:
			if ctx.Err() != nil {
				return
			}
			switch f.Operation {
			case acquire, rejected:
				if f.Operation == rejected && cached.Token == "" {
					return
				}
				if f.Operation == rejected || !cached.Expires.After(time.Now()) {
					cached, err = s.host.Acquire(ctx, subject, lease)
					if err != nil || cached.Subject != subject || cached.Token == "" || !cached.Expires.After(time.Now()) {
						return
					}
				}
				f.Grant = &cached
			case minecraftProfile:
				profile, profileErr := s.host.MinecraftProfile(ctx, subject)
				switch {
				case profileErr == nil:
					f.Profile = &profile
				case errors.Is(profileErr, ErrProfile):
					f.Failure = "profile"
				case errors.Is(profileErr, ErrProfileUnavailable):
					f.Failure = "profile_unavailable"
				default:
					return
				}
			case handoff:
				if cached.Token == "" || !cached.Expires.After(time.Now()) {
					return
				}
				f.Delivery, err = s.host.Handoff(ctx, subject, f.Assignment)
				f.Assignment = nil
				if err != nil {
					f.Failure = "assignment"
					f.Delivery = ""
				}
			default:
				return
			}
			if ctx.Err() != nil || write(c, f) != nil {
				return
			}
		}
	}
}
func request(f frame) bool {
	if f.Failure != "" || f.Grant != nil || f.Delivery != "" || f.Subject != "" || f.Profile != nil {
		return false
	}
	switch f.Operation {
	case hello, acquire, rejected, minecraftProfile, disconnect:
		return f.Assignment == nil
	case handoff:
		return len(f.Assignment) > 0
	}
	return false
}

type Client struct {
	conn    net.Conn
	ctx     context.Context
	cancel  context.CancelFunc
	hello   frame
	mu      sync.Mutex
	seq     uint64
	pending atomic.Uint64
	replies chan frame
}

func Dial(ctx context.Context) (*Client, error) {
	connect, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	c, err := dial(connect)
	if err != nil {
		if errors.Is(err, ErrTrust) {
			return nil, err
		}
		return nil, ErrMissing
	}
	c.SetDeadline(time.Now().Add(timeout))
	if err = authenticate(c, Launcher); err != nil {
		c.Close()
		return nil, err
	}
	return handshake(c)
}

func handshake(c net.Conn) (*Client, error) {
	if err := write(c, frame{Version: 1, Operation: hello, ID: 1}); err != nil {
		c.Close()
		return nil, ErrMissing
	}
	f, err := read(c)
	if err != nil || f.Operation != hello || f.ID != 1 || f.Failure != "" || f.Session == "" || f.Generation == 0 || f.Subject == "" || f.Grant != nil || f.Assignment != nil || f.Delivery != "" {
		c.Close()
		if f.Failure == "storage" {
			return nil, ErrStorage
		}
		if errors.Is(err, ErrVersion) {
			return nil, err
		}
		return nil, ErrMissing
	}
	c.SetDeadline(time.Time{})
	ctx, cancel := context.WithCancel(context.Background())
	client := &Client{conn: c, ctx: ctx, cancel: cancel, hello: f, seq: 1, replies: make(chan frame)}
	go client.receive()
	return client, nil
}

func (c *Client) receive() {
	defer c.Close()
	for {
		f, err := read(c.conn)
		if err != nil || !c.pending.CompareAndSwap(f.ID, 0) || f.Session != c.hello.Session || f.Generation != c.hello.Generation || f.Assignment != nil || f.Subject != "" ||
			(f.Profile != nil && f.Operation != minecraftProfile) {
			return
		}
		select {
		case c.replies <- f:
		case <-c.ctx.Done():
			return
		}
	}
}
func (c *Client) Close()                   { c.cancel(); c.conn.Close() }
func (c *Client) Context() context.Context { return c.ctx }
func (c *Client) Subject() string          { return c.hello.Subject }
func (c *Client) call(ctx context.Context, op string, payload []byte) (frame, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() != nil || c.ctx.Err() != nil {
		return frame{}, ErrMissing
	}
	c.seq++
	req := frame{Version: 1, ID: c.seq, Operation: op, Session: c.hello.Session, Generation: c.hello.Generation, Assignment: payload}
	c.pending.Store(req.ID)
	if write(c.conn, req) == nil {
		select {
		case f := <-c.replies:
			if f.Operation == op && c.ctx.Err() == nil {
				return f, nil
			}
		case <-c.ctx.Done():
		case <-ctx.Done():
		case <-time.After(30 * time.Second):
		}
	}
	c.Close()
	return frame{}, ErrMissing
}
func (c *Client) Acquire(ctx context.Context) (Grant, error) {
	return c.issue(ctx, acquire)
}

// Reacquire bypasses the cached grant only after Arena explicitly reports expiry.
func (c *Client) Reacquire(ctx context.Context) (Grant, error) {
	return c.issue(ctx, rejected)
}
func (c *Client) issue(ctx context.Context, op string) (Grant, error) {
	f, err := c.call(ctx, op, nil)
	if err != nil {
		return Grant{}, err
	}
	if f.Failure != "" || f.Delivery != "" || f.Grant == nil || f.Grant.Subject != c.Subject() || f.Grant.Token == "" || !f.Grant.Expires.After(time.Now()) || f.Grant.Expires.After(time.Now().Add(5*time.Minute)) {
		c.Close()
		return Grant{}, ErrProtocol
	}
	return *f.Grant, nil
}
func (c *Client) MinecraftProfile(ctx context.Context) (Profile, error) {
	f, err := c.call(ctx, minecraftProfile, nil)
	if err != nil {
		return Profile{}, err
	}
	if f.Profile == nil && f.Grant == nil && f.Assignment == nil && f.Delivery == "" {
		if f.Failure == "profile" {
			return Profile{}, ErrProfile
		}
		if f.Failure == "profile_unavailable" {
			return Profile{}, ErrProfileUnavailable
		}
	}
	if f.Failure != "" || f.Profile == nil || f.Grant != nil || f.Assignment != nil || f.Delivery != "" {
		c.Close()
		return Profile{}, ErrProtocol
	}
	raw, decodeErr := hex.DecodeString(f.Profile.ID)
	if decodeErr != nil || len(raw) != 16 || f.Profile.Name == "" {
		c.Close()
		return Profile{}, ErrProtocol
	}
	return *f.Profile, nil
}

func (c *Client) Handoff(ctx context.Context, id string, body []byte) error {
	f, err := c.call(ctx, handoff, body)
	if err != nil {
		return err
	}
	if f.Failure == "assignment" && f.Grant == nil && f.Delivery == "" {
		return ErrAssignment
	}
	if f.Failure != "" || id == "" || f.Delivery != id || f.Grant != nil {
		c.Close()
		return ErrProtocol
	}
	return nil
}
