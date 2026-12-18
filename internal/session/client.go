package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"time"
)

type Client struct {
	store       Store
	http        *http.Client
	mu          sync.Mutex
	parent      string
	expiry      time.Time
	generation  string
	cancelLogin context.CancelFunc
	attempt     string
}

func New(dir string) *Client {
	return &Client{
		store: Store{DataDir: dir, Issuer: "https://ha.mcnb.dev", ClientID: "samuel-desktop"},
		http:  &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

type tokenResult struct {
	Access   string    `json:"access_token"`
	Refresh  string    `json:"refresh_token"`
	Subject  string    `json:"subject"`
	Until    time.Time `json:"refresh_until"`
	Revoke   string    `json:"revoke_handle"`
	Lifetime int       `json:"expires_in"`
	Lease    string    `json:"lease_id"`
}

func (c *Client) post(ctx context.Context, path, bearer string, fields map[string]string) (tokenResult, error) {
	var resp struct {
		Success bool        `json:"success"`
		Data    tokenResult `json:"data"`
	}
	body, err := json.Marshal(fields)
	if err != nil {
		return tokenResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.store.Issuer+path, bytes.NewReader(body))
	if err != nil {
		return tokenResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	var connected atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}))
	res, err := c.http.Do(req)
	if err != nil && !connected.Load() {
		return tokenResult{}, errUnsent
	}
	if err != nil {
		return tokenResult{}, errors.New("cannot reach Armorial Core")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&resp) != nil || !resp.Success {
		return tokenResult{}, fmt.Errorf("Armorial request failed (HTTP %d)", res.StatusCode)
	}
	return resp.Data, nil
}

func (c *Client) pair(ctx context.Context, fields map[string]string) (Account, tokenResult, error) {
	fields["client_id"] = c.store.ClientID
	pair, err := c.post(ctx, "/oauth/token", "", fields)
	if err != nil {
		return Account{}, tokenResult{}, err
	}
	a := Account{Subject: pair.Subject, RefreshToken: pair.Refresh, RefreshUntil: pair.Until, RevokeHandle: pair.Revoke, Generation: nonce()}
	if !valid(a) || !a.RefreshUntil.After(time.Now()) || pair.Access == "" || pair.Lifetime <= 0 {
		return Account{}, tokenResult{}, ErrInvalid
	}
	return a, pair, nil
}

func (c *Client) Subject() (string, error) {
	a, err := c.store.Current()
	if err != nil {
		return "", err
	}
	if !time.Now().Before(a.RefreshUntil) {
		return "", ErrLoginRequired
	}
	return a.Subject, nil
}

func (c *Client) Login(ctx context.Context, open func(string)) (string, error) {
	c.mu.Lock()
	if c.cancelLogin != nil {
		c.cancelLogin()
	}
	attempt := nonce()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	c.cancelLogin = cancel
	c.attempt = attempt
	c.mu.Unlock()
	fields, err := authorize(ctx, open)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.attempt != attempt {
		return "", ErrChanged
	}
	c.cancelLogin = nil
	if err != nil {
		return "", err
	}
	existing, err := c.store.Current()
	if err == nil {
		if existing.RefreshUntil.After(time.Now()) {
			return "", ErrChanged
		}
		if err = c.store.Logout(existing.Generation); err != nil {
			return "", err
		}
	} else if !errors.Is(err, ErrLoginRequired) {
		return "", err
	}
	start := time.Now()
	a, pair, err := c.pair(ctx, fields)
	if err != nil {
		return "", err
	}
	if err = c.store.Login(a); err != nil {
		c.revoke(ctx, a.RevokeHandle)
		return "", err
	}
	c.install(a, pair, start)
	return a.Subject, nil
}

func (c *Client) install(a Account, pair tokenResult, start time.Time) {
	c.generation = a.Generation
	c.parent = pair.Access
	c.expiry = start.Add(time.Duration(pair.Lifetime) * time.Second)
}

// Called with mu held. The subject chosen by a caller must still be active
// when the request reaches Core, including after a concurrent switch.
func (c *Client) ensure(ctx context.Context, subject string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := c.store.Current()
	if err != nil {
		return err
	}
	if current.Subject != subject {
		return ErrChanged
	}
	start := time.Now()
	if c.generation == current.Generation && start.Add(15*time.Second).Before(c.expiry) {
		return nil
	}
	var next Account
	var pair tokenResult
	err = c.store.Rotate(current.Generation, func(old Account) (Account, error) {
		var err error
		next, pair, err = c.pair(ctx, map[string]string{"grant_type": "refresh_token", "refresh_token": old.RefreshToken})
		return next, err
	})
	if err != nil {
		return err
	}
	c.install(next, pair, start)
	return nil
}

type Grant struct {
	Access  string
	Expires time.Time
}

func (c *Client) Exchange(ctx context.Context, subject, resource, scope, lease string) (Grant, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensure(ctx, subject); err != nil {
		return Grant{}, err
	}
	start := time.Now()
	result, err := c.post(ctx, "/oauth/token", "", map[string]string{
		"grant_type":         "urn:ietf:params:oauth:grant-type:token-exchange",
		"subject_token_type": "urn:ietf:params:oauth:token-type:access_token",
		"client_id":          c.store.ClientID, "subject_token": c.parent,
		"resource": resource, "scope": scope, "lease_id": lease,
	})
	if err != nil {
		return Grant{}, err
	}
	if result.Access == "" || result.Refresh != "" || result.Lifetime <= 0 || result.Lifetime > 300 {
		return Grant{}, ErrInvalid
	}
	return Grant{result.Access, start.Add(time.Duration(result.Lifetime) * time.Second)}, nil
}

func (c *Client) Lease(ctx context.Context, subject, action, id string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensure(ctx, subject); err != nil {
		return "", err
	}
	result, err := c.post(ctx, "/oauth/desktop/session", c.parent, map[string]string{"action": action, "lease_id": id})
	if err != nil {
		return "", err
	}
	if result.Lease == "" || action != "open" && id != result.Lease {
		return "", ErrInvalid
	}
	return result.Lease, nil
}

func (c *Client) revoke(ctx context.Context, handle string) error {
	_, err := c.post(ctx, "/oauth/desktop/session", "", map[string]string{"action": "revoke", "revoke_handle": handle})
	return err
}

func (c *Client) RetryRevocations(ctx context.Context) error {
	pending, err := c.store.Pending()
	if err != nil {
		return err
	}
	for _, handle := range pending {
		if err := c.revoke(ctx, handle); err != nil {
			return err
		}
		if err := c.store.Acknowledge(handle); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) Logout(ctx context.Context) error {
	c.mu.Lock()
	if c.cancelLogin != nil {
		c.cancelLogin()
		c.cancelLogin = nil
	}
	c.attempt = ""
	c.parent = ""
	c.generation = ""
	a, err := c.store.Current()
	if err == nil {
		err = c.store.Logout(a.Generation)
	}
	c.mu.Unlock()
	if err != nil && !errors.Is(err, ErrLoginRequired) {
		if a.RevokeHandle != "" {
			c.revoke(ctx, a.RevokeHandle)
		}
		return err
	}
	return c.RetryRevocations(ctx)
}
