package gluetun

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTunnel is gluetun's control server over a tunnel that lands on the next address of a list at every start (the
// last one repeats). blind makes /v1/publicip/ip answer without an address, as gluetun does once its lookups fail.
type fakeTunnel struct {
	mu      sync.Mutex
	addrs   []string
	at      int
	running bool
	blind   bool
	starts  int // tunnel starts asked through the control server
}

func (f *fakeTunnel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/vpn/status":
		st := "stopped"
		if f.running {
			st = "running"
		}
		json.NewEncoder(w).Encode(map[string]string{"status": st})
	case "PUT /v1/vpn/status":
		var b struct{ Status string }
		json.NewDecoder(r.Body).Decode(&b)
		if b.Status == "running" && !f.running {
			f.starts++
			if f.at < len(f.addrs)-1 {
				f.at++
			}
		}
		f.running = b.Status == "running"
		json.NewEncoder(w).Encode(map[string]string{"outcome": b.Status})
	case "GET /v1/publicip/ip":
		ip := ""
		if f.running && !f.blind {
			ip = f.addrs[f.at]
		}
		json.NewEncoder(w).Encode(map[string]string{"public_ip": ip, "country": "Spain", "city": "Valencia"})
	default:
		http.NotFound(w, r)
	}
}

// probe is what a request through the tunnel would see.
func (f *fakeTunnel) probe(context.Context) (Exit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.running {
		return Exit{}, fmt.Errorf("no route")
	}
	return Exit{IP: f.addrs[f.at], Country: "ES"}, nil
}

func (f *fakeTunnel) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts
}

func newClient(t *testing.T, f *fakeTunnel) (*Client, *[]string) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	var mu sync.Mutex
	var lines []string
	c := &Client{BaseURL: srv.URL, Refused: &Refused{}, Attempts: 4, Pause: time.Hour,
		StatusTimeout: time.Second, IPTimeout: 300 * time.Millisecond, Poll: 5 * time.Millisecond, ProbeAfter: 20 * time.Millisecond,
		Log: func(f string, a ...any) { mu.Lock(); lines = append(lines, fmt.Sprintf(f, a...)); mu.Unlock() }}
	return c, &lines
}

// The address a trigger leaves is remembered, and a reconnect passes over it and over those remembered before, where
// "different from the last one" alone would have settled on the first of them.
func TestReconnectPassesOverRefusedAddresses(t *testing.T) {
	f := &fakeTunnel{addrs: []string{"10.0.0.1", "10.0.0.2", "10.0.0.1", "10.0.0.3"}, running: true}
	c, lines := newClient(t, f)
	c.Refused.Add("10.0.0.2")
	ip, err := c.Reconnect(context.Background(), true)
	if err != nil || ip != "10.0.0.3" {
		t.Fatalf("got %q, %v; log:\n%s", ip, err, strings.Join(*lines, "\n"))
	}
	if f.count() != 3 {
		t.Errorf("%d tunnel starts, want 3: one onto a refused address, one back onto the address before, one onto a new one", f.count())
	}
	if !c.Refused.Has("10.0.0.1") || c.Refused.Has("10.0.0.3") {
		t.Errorf("remembered: before %v, new %v", c.Refused.Has("10.0.0.1"), c.Refused.Has("10.0.0.3"))
	}
}

// gluetun reports no address at all (its lookups fail): the probe tells the address before and after, so one cycle
// onto a new address is seen as one, and the card has an exit again.
func TestReconnectAsksTheProbeWhenGluetunHasNoAddress(t *testing.T) {
	f := &fakeTunnel{addrs: []string{"10.0.0.1", "10.0.0.2"}, running: true, blind: true}
	c, lines := newClient(t, f)
	c.Probe = f.probe
	if e, err := c.Exit(context.Background()); err != nil || e.IP != "10.0.0.1" || e.Country != "ES" {
		t.Fatalf("exit before: %+v, %v", e, err)
	}
	ip, err := c.Reconnect(context.Background(), true)
	if err != nil || ip != "10.0.0.2" || f.count() != 1 {
		t.Fatalf("got %q, %v after %d starts; log:\n%s", ip, err, f.count(), strings.Join(*lines, "\n"))
	}
	if !c.Refused.Has("10.0.0.1") {
		t.Error("the address before was not remembered")
	}
	if e, _ := c.Exit(context.Background()); e.IP != "10.0.0.2" {
		t.Errorf("exit after: %+v", e)
	}
}

// Every address the region has is refused: the round ends after its attempts, later triggers are held back instead of
// cycling the tunnel on, and a reconnect asked by hand still goes ahead.
func TestReconnectStopsWhenOnlyRefusedAddressesAreLeft(t *testing.T) {
	f := &fakeTunnel{addrs: []string{"10.0.0.1", "10.0.0.2", "10.0.0.1", "10.0.0.2", "10.0.0.1", "10.0.0.2", "10.0.0.4"}, running: true}
	c, _ := newClient(t, f)
	c.Refused.Add("10.0.0.2")
	if ip, err := c.Reconnect(context.Background(), true); err == nil || ip != "" || !strings.Contains(err.Error(), "no reconnect before") {
		t.Fatalf("got %q, %v", ip, err)
	}
	if f.count() != 4 {
		t.Fatalf("%d tunnel starts, want the 4 attempts", f.count())
	}
	if _, paused := c.Paused(); !paused {
		t.Fatal("not paused after a round that found nothing")
	}
	if _, err := c.Reconnect(context.Background(), true); err == nil || f.count() != 4 {
		t.Fatalf("a trigger during the pause: %v, %d starts", err, f.count())
	}
	ip, err := c.Reconnect(context.Background(), false)
	if err != nil || ip != "10.0.0.4" {
		t.Fatalf("by hand: %q, %v", ip, err)
	}
	if _, paused := c.Paused(); paused {
		t.Error("still paused on a new address")
	}
}

// Nothing can tell the address (gluetun has none, no probe): one cycle, no error, no address, where three cycles of
// ninety seconds each used to pass.
func TestReconnectCyclesOnceWhenNothingTellsTheAddress(t *testing.T) {
	f := &fakeTunnel{addrs: []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"}, running: true, blind: true}
	c, lines := newClient(t, f)
	ip, err := c.Reconnect(context.Background(), true)
	if err != nil || ip != "" || f.count() != 1 {
		t.Fatalf("got %q, %v after %d starts; log:\n%s", ip, err, f.count(), strings.Join(*lines, "\n"))
	}
	if c.Refused.Count() != 0 {
		t.Errorf("%d addresses remembered without knowing any", c.Refused.Count())
	}
}

func TestRefusedExpiresAndSurvivesARestart(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	path := filepath.Join(t.TempDir(), "state", "refused.json")
	r := &Refused{TTL: 24 * time.Hour, Path: path, Now: clock}
	r.Add("10.0.0.1")
	now = now.Add(20 * time.Hour)
	r.Add("10.0.0.2")
	again := &Refused{TTL: 24 * time.Hour, Path: path, Now: clock} // the agent restarted
	if !again.Has("10.0.0.1") || !again.Has("10.0.0.2") || again.Count() != 2 {
		t.Fatalf("after a restart: %v %v, %d", again.Has("10.0.0.1"), again.Has("10.0.0.2"), again.Count())
	}
	now = now.Add(5 * time.Hour) // 25 h after the first, 5 h after the second
	if again.Has("10.0.0.1") || !again.Has("10.0.0.2") || again.Count() != 1 {
		t.Fatalf("a day later: %v %v, %d", again.Has("10.0.0.1"), again.Has("10.0.0.2"), again.Count())
	}
	var none *Refused
	none.Add("10.0.0.9")
	if none.Has("10.0.0.9") || none.Count() != 0 {
		t.Error("a nil list remembered something")
	}
}
