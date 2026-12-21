// Package gluetun talks to gluetun's control server: where the tunnel exits, and a reconnect that cycles the VPN until
// it exits at an address that is new and was not refused lately. Ported from docker-log-watchdog. gluetun is an
// optional provider for the agent: with no URL configured nothing here runs.
package gluetun

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// Client is one gluetun control server.
type Client struct {
	BaseURL string
	APIKey  string
	HTTP    *http.Client
	Log     func(string, ...any)

	// Probe asks for the exit address from inside the tunnel. gluetun fills /v1/publicip/ip from lookup services after
	// each connect, and once those lookups fail (seen after a day of frequent reconnects) the address reads empty
	// while the tunnel works. Optional: without it an empty answer stays empty.
	Probe func(ctx context.Context) (Exit, error)
	// Refused holds the addresses a trigger left because a site refused them; no reconnect settles on one of them.
	Refused *Refused

	Attempts      int           // reconnect cycles in one round before giving up (8)
	Pause         time.Duration // after a round that found only refused addresses, no triggered reconnect for this long (1h)
	StatusTimeout time.Duration // wait for the tunnel to report stopped/running (30s)
	IPTimeout     time.Duration // wait for the tunnel's address after a cycle (90s)
	Poll          time.Duration // between polls (2s)
	ProbeAfter    time.Duration // after a cycle, how long gluetun gets to report the address before the probe is asked (6s)
	ProbeEvery    time.Duration // how long a probed address serves Exit before the probe is asked again (10m)

	mu         sync.Mutex
	probed     Exit
	probedAt   time.Time
	pauseUntil time.Time
}

// Exit is what /v1/publicip/ip reports.
type Exit struct {
	IP      string `json:"public_ip"`
	Country string `json:"country"`
	Region  string `json:"region"`
	City    string `json:"city"`
}

// String is the card's exit text: "France, Paris", "Spain", or "" when unknown.
func (e Exit) String() string {
	switch {
	case e.Country != "" && e.City != "":
		return e.Country + ", " + e.City
	case e.Country != "":
		return e.Country
	default:
		return ""
	}
}

func (c *Client) defaults() {
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 10 * time.Second}
	}
	if c.Attempts <= 0 {
		c.Attempts = 8
	}
	if c.Pause <= 0 {
		c.Pause = time.Hour
	}
	if c.ProbeAfter <= 0 {
		c.ProbeAfter = 6 * time.Second
	}
	if c.ProbeEvery <= 0 {
		c.ProbeEvery = 10 * time.Minute
	}
	if c.StatusTimeout <= 0 {
		c.StatusTimeout = 30 * time.Second
	}
	if c.IPTimeout <= 0 {
		c.IPTimeout = 90 * time.Second
	}
	if c.Poll <= 0 {
		c.Poll = 2 * time.Second
	}
	if c.Log == nil {
		c.Log = func(string, ...any) {}
	}
}

func (c *Client) do(ctx context.Context, method, path string, body []byte, out any) error {
	c.defaults()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.APIKey != "" {
		req.Header.Set("X-API-Key", c.APIKey)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("gluetun %s %s: status %d", method, path, resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// PublicIP is gluetun's own answer to where the tunnel exits. An empty IP means the tunnel is down, the address is
// not resolved yet, or gluetun's lookup of it failed.
func (c *Client) PublicIP(ctx context.Context) (Exit, error) {
	var e Exit
	err := c.do(ctx, http.MethodGet, "/v1/publicip/ip", nil, &e)
	return e, err
}

// Exit is where the tunnel exits: gluetun's answer, or the probe's when gluetun has none while the tunnel runs. A
// probed address is kept for ProbeEvery, since the card asks every minute.
func (c *Client) Exit(ctx context.Context) (Exit, error) {
	c.defaults()
	e, err := c.PublicIP(ctx)
	if err != nil || e.IP != "" || c.Probe == nil {
		return e, err
	}
	c.mu.Lock()
	cached, at := c.probed, c.probedAt
	c.mu.Unlock()
	if cached.IP != "" && time.Since(at) < c.ProbeEvery {
		return cached, nil
	}
	if st, err := c.Status(ctx); err != nil || st != "running" {
		return e, nil
	}
	p, err := c.Probe(ctx)
	if err != nil || p.IP == "" {
		return e, nil
	}
	c.remember(p)
	return p, nil
}

func (c *Client) remember(e Exit) {
	c.mu.Lock()
	c.probed, c.probedAt = e, time.Now()
	c.mu.Unlock()
}

// current asks afresh, for a reconnect: gluetun, then the probe. Empty when neither knows.
func (c *Client) current(ctx context.Context) string {
	if e, err := c.PublicIP(ctx); err == nil && e.IP != "" {
		return e.IP
	}
	if c.Probe != nil {
		if e, err := c.Probe(ctx); err == nil && e.IP != "" {
			c.remember(e)
			return e.IP
		}
	}
	return ""
}

// Status returns "running" or "stopped".
func (c *Client) Status(ctx context.Context) (string, error) {
	var s struct {
		Status string `json:"status"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/vpn/status", nil, &s)
	return s.Status, err
}

// SetStatus asks for "running" or "stopped".
func (c *Client) SetStatus(ctx context.Context, status string) error {
	b, _ := json.Marshal(map[string]string{"status": status})
	return c.do(ctx, http.MethodPut, "/v1/vpn/status", b, nil)
}

// Reconnect cycles the tunnel until it exits at an address that is neither the one before nor one remembered as
// refused, and returns it. refused says a site refused the address before (a trigger fired): it is then remembered,
// and a round that finds nothing else pauses triggered reconnects for Pause, since cycling on would only walk the
// same refused servers. A reconnect asked by hand passes false: it remembers nothing and no pause holds it. When
// nothing can tell the tunnel's address, one cycle is all there is to do and the address returned is empty.
func (c *Client) Reconnect(ctx context.Context, refused bool) (string, error) {
	c.defaults()
	if refused {
		c.mu.Lock()
		until := c.pauseUntil
		c.mu.Unlock()
		if time.Now().Before(until) {
			return "", fmt.Errorf("no reconnect before %s: the last round found only refused addresses", until.Format("15:04"))
		}
	}
	before := c.current(ctx)
	if refused {
		c.Refused.Add(before)
	}
	c.Log("gluetun: reconnecting, address before %q, %d remembered as refused", before, c.Refused.Count())
	for attempt := 1; attempt <= c.Attempts; attempt++ {
		if err := c.SetStatus(ctx, "stopped"); err != nil {
			return "", fmt.Errorf("stop: %w", err)
		}
		c.waitStatus(ctx, "stopped")
		c.remember(Exit{}) // whatever the probe said belongs to the tunnel that just stopped
		if err := c.SetStatus(ctx, "running"); err != nil {
			return "", fmt.Errorf("start: %w", err)
		}
		if err := c.waitStatus(ctx, "running"); err != nil {
			c.Log("gluetun: attempt %d/%d, tunnel did not come back: %v", attempt, c.Attempts, err)
			continue
		}
		ip, err := c.waitExit(ctx, before)
		switch {
		case err != nil:
			c.Log("gluetun: reconnected, but %v", err)
			return "", nil
		case ip == before:
			c.Log("gluetun: attempt %d/%d: the same address again", attempt, c.Attempts)
		case c.Refused.Has(ip):
			c.Log("gluetun: attempt %d/%d: %s is remembered as refused", attempt, c.Attempts, ip)
		default:
			c.Log("gluetun: reconnected, new address %s", ip)
			c.mu.Lock()
			c.pauseUntil = time.Time{}
			c.mu.Unlock()
			return ip, nil
		}
	}
	if !refused {
		return "", fmt.Errorf("%d attempts found only the address before or refused ones (%d remembered)", c.Attempts, c.Refused.Count())
	}
	until := time.Now().Add(c.Pause)
	c.mu.Lock()
	c.pauseUntil = until
	c.mu.Unlock()
	return "", fmt.Errorf("%d attempts found only the address before or refused ones (%d remembered); no reconnect before %s",
		c.Attempts, c.Refused.Count(), until.Format("15:04"))
}

// Paused reports whether triggered reconnects are held back, and until when: the last round found only refused
// addresses.
func (c *Client) Paused() (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pauseUntil, time.Now().Before(c.pauseUntil)
}

func (c *Client) waitStatus(ctx context.Context, want string) error {
	deadline := time.Now().Add(c.StatusTimeout)
	for time.Now().Before(deadline) {
		if s, err := c.Status(ctx); err == nil && s == want {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.Poll):
		}
	}
	return fmt.Errorf("timed out waiting for status %q", want)
}

// waitExit waits for the tunnel's address after a cycle. gluetun's answer counts at once when it differs from the
// address before; an answer equal to it may be a leftover, so it counts only once gluetun has had ProbeAfter. From
// then on the probe is asked too and, having gone through the tunnel itself, wins over gluetun's answer.
func (c *Client) waitExit(ctx context.Context, before string) (string, error) {
	start := time.Now()
	deadline := start.Add(c.IPTimeout)
	var probeErr error
	for time.Now().Before(deadline) {
		e, err := c.PublicIP(ctx)
		known := err == nil && e.IP != ""
		settled := time.Since(start) >= c.ProbeAfter
		if known && e.IP != before {
			return e.IP, nil
		}
		if settled && c.Probe != nil {
			p, err := c.Probe(ctx)
			if err == nil && p.IP != "" {
				c.remember(p)
				return p.IP, nil
			}
			probeErr = err
		}
		if settled && known {
			return e.IP, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(c.Poll):
		}
	}
	if probeErr != nil {
		return "", fmt.Errorf("nothing reports the tunnel's address within %s: gluetun has none, and %v", c.IPTimeout, probeErr)
	}
	return "", fmt.Errorf("nothing reports the tunnel's address within %s: gluetun has none", c.IPTimeout)
}
