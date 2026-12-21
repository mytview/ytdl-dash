package gluetun

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Refused remembers the exit addresses a site refused, each for TTL, so that a reconnect does not settle on one of
// them again: a VPN region has a handful of servers, and cycling only until the address differs from the last one
// walks in circles among the refused ones. With a Path the list survives an agent restart. A nil *Refused remembers
// nothing.
type Refused struct {
	TTL  time.Duration    // how long an address stays refused (24h)
	Path string           // optional file
	Now  func() time.Time // the clock, for tests

	mu     sync.Mutex
	until  map[string]time.Time
	loaded bool
}

func (r *Refused) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// loadLocked reads the file once and drops what has expired.
func (r *Refused) loadLocked() {
	if !r.loaded {
		r.loaded = true
		r.until = map[string]time.Time{}
		if r.Path != "" {
			if b, err := os.ReadFile(r.Path); err == nil {
				json.Unmarshal(b, &r.until)
			}
		}
		if r.until == nil { // the file held null
			r.until = map[string]time.Time{}
		}
	}
	now := r.now()
	for ip, t := range r.until {
		if !t.After(now) {
			delete(r.until, ip)
		}
	}
}

func (r *Refused) saveLocked() {
	if r.Path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(r.Path), 0o755); err != nil {
		return
	}
	b, _ := json.Marshal(r.until)
	tmp := r.Path + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		os.Rename(tmp, r.Path)
	}
}

// Add remembers ip as refused, from now for TTL.
func (r *Refused) Add(ip string) {
	if r == nil || ip == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loadLocked()
	ttl := r.TTL
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	r.until[ip] = r.now().Add(ttl)
	r.saveLocked()
}

// Has reports whether ip was refused less than TTL ago.
func (r *Refused) Has(ip string) bool {
	if r == nil || ip == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loadLocked()
	_, ok := r.until[ip]
	return ok
}

// Count is how many addresses are remembered now.
func (r *Refused) Count() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loadLocked()
	return len(r.until)
}
