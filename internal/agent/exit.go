package agent

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/mytview/ytdl-dash/internal/gluetun"
)

// probeScript fetches the URL given as its first argument with the first of curl, wget and Python (which ytdl-sub
// itself runs on) that the container has. One tool, one try of ten seconds: while the tunnel is down every one of them
// would only wait it out again.
const probeScript = `if command -v curl >/dev/null 2>&1; then curl -fsS -m 10 "$1"; ` +
	`elif command -v wget >/dev/null 2>&1; then wget -q -T 10 -O - "$1"; ` +
	`else python3 -c 'import sys, urllib.request; sys.stdout.write(urllib.request.urlopen(sys.argv[1], timeout=10).read().decode())' "$1"; fi 2>/dev/null`

// probeExit asks EXIT_PROBE from inside the ytdl-sub container. That container sits in the tunnel, so the answer is the
// address sites see, whatever gluetun's own lookup of it managed.
func (s *Service) probeExit(ctx context.Context) (gluetun.Exit, error) {
	if !s.dockerUp.Load() {
		return gluetun.Exit{}, fmt.Errorf("the docker socket does not answer, so %s cannot be asked", s.cfg.Container)
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	out, err := s.docker.ExecOutput(ctx, s.cfg.Container, []string{"sh", "-c", probeScript, "probe", s.cfg.ExitProbe})
	if err != nil {
		return gluetun.Exit{}, fmt.Errorf("%s got no answer from %s", s.cfg.Container, s.cfg.ExitProbe)
	}
	e, ok := parseProbe(out)
	if !ok {
		return gluetun.Exit{}, fmt.Errorf("%s answered without an address", s.cfg.ExitProbe)
	}
	return e, nil
}

// parseProbe reads an address out of a probe's answer: Cloudflare's trace (lines of key=value, ip and loc among them)
// or a body that is nothing but the address.
func parseProbe(body string) (gluetun.Exit, bool) {
	var e gluetun.Exit
	for _, line := range strings.Split(body, "\n") {
		switch k, v, _ := strings.Cut(strings.TrimSpace(line), "="); k {
		case "ip":
			e.IP = v
		case "loc":
			e.Country = v
		}
	}
	if e.IP == "" {
		e = gluetun.Exit{IP: strings.TrimSpace(body)}
	}
	if _, err := netip.ParseAddr(e.IP); err != nil {
		return gluetun.Exit{}, false
	}
	return e, true
}
