package actions

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseEnvNewAndLegacy(t *testing.T) {
	t.Setenv("TRIGGERS", "Sign in to confirm => gluetun-reconnect; HTTP Error 429 => notify:https://ntfy.sh/x ; oops => restart:ytdlsub-main")
	t.Setenv("TRIGGER_COOLDOWN", "60")
	ts, err := ParseEnv()
	if err != nil || len(ts) != 3 || ts[0].Action != "gluetun-reconnect" || ts[1].Match != "HTTP Error 429" || ts[2].Action != "restart:ytdlsub-main" || ts[0].Cooldown != time.Minute {
		t.Fatalf("new syntax: %v %+v", err, ts)
	}
	os.Unsetenv("TRIGGERS")
	t.Setenv("TRIGGER_STRINGS", "Sign in to confirm you, Too Many Requests")
	t.Setenv("RESTART_TARGET", "gluetun-reconnect")
	ts, err = ParseEnv()
	if err != nil || len(ts) != 2 || ts[1].Action != "gluetun-reconnect" {
		t.Fatalf("legacy: %v %+v", err, ts)
	}
	t.Setenv("TRIGGERS", "x => dance")
	if _, err := ParseEnv(); err == nil {
		t.Error("unknown action accepted")
	}
}

func TestFeedFiresOncePerCooldown(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { atomic.AddInt32(&hits, 1) }))
	defer srv.Close()
	var reconnects int32
	r := &Runner{Triggers: []*Trigger{{Match: "Sign in", Action: "gluetun-reconnect", Cooldown: time.Hour}, {Match: "Sign in", Action: "notify:" + srv.URL, Cooldown: time.Hour}},
		Hooks: Hooks{Instance: "t", Reconnect: func(context.Context) (string, error) { atomic.AddInt32(&reconnects, 1); return "1.2.3.4", nil }}}
	for i := 0; i < 5; i++ {
		r.Feed("ERROR: Sign in to confirm you're not a bot")
	}
	r.Feed("nothing here")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && (atomic.LoadInt32(&hits) < 1 || atomic.LoadInt32(&reconnects) < 1) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if atomic.LoadInt32(&reconnects) != 1 || atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("reconnects %d notifies %d", reconnects, hits)
	}
}

// gluetun-reconnect waits for several matching lines in a short time: one refusal also happens on a good address.
func TestReconnectWaitsForSeveralLines(t *testing.T) {
	var reconnects int32
	tr := &Trigger{Match: "Sign in", Action: "gluetun-reconnect", Cooldown: time.Hour, After: 3, Within: 80 * time.Millisecond}
	r := &Runner{Triggers: []*Trigger{tr}, Hooks: Hooks{Reconnect: func(context.Context) (string, error) { atomic.AddInt32(&reconnects, 1); return "1.2.3.4", nil }}}
	line := "ERROR: Sign in to confirm you're not a bot"
	r.Feed(line)
	r.Feed(line)
	time.Sleep(120 * time.Millisecond) // the two lines age out
	r.Feed(line)
	r.Feed(line)
	time.Sleep(30 * time.Millisecond)
	if n := atomic.LoadInt32(&reconnects); n != 0 {
		t.Fatalf("fired %d times on two lines within the time", n)
	}
	r.Feed(line) // the third within the time
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && atomic.LoadInt32(&reconnects) < 1 {
		time.Sleep(5 * time.Millisecond)
	}
	if n := atomic.LoadInt32(&reconnects); n != 1 {
		t.Fatalf("fired %d times on the third line", n)
	}
}

func TestParseEnvAfterAndWithin(t *testing.T) {
	t.Setenv("TRIGGERS", "Sign in to confirm => gluetun-reconnect; HTTP Error 429 => notify:https://ntfy.sh/x")
	ts, err := ParseEnv()
	if err != nil || ts[0].After != 3 || ts[1].After != 1 || ts[0].Within != 2*time.Minute {
		t.Fatalf("defaults: %v, reconnect after %d within %s, notify after %d", err, ts[0].After, ts[0].Within, ts[1].After)
	}
	t.Setenv("TRIGGER_AFTER", "1")
	t.Setenv("TRIGGER_WITHIN", "30")
	ts, err = ParseEnv()
	if err != nil || ts[0].After != 1 || ts[1].After != 1 || ts[0].Within != 30*time.Second {
		t.Fatalf("set: %v, %d %d %s", err, ts[0].After, ts[1].After, ts[0].Within)
	}
	t.Setenv("TRIGGER_AFTER", "0")
	if _, err := ParseEnv(); err == nil {
		t.Error("TRIGGER_AFTER=0 accepted")
	}
}
