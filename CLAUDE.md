# ytdl-dash

Two Go programs for people who run [ytdl-sub](https://github.com/jmbannon/ytdl-sub) in Docker: an **agent** that
runs beside each ytdl-sub container and a **dashboard** that shows a fleet of them. The README is the user-facing
document; this file is the brief for working on the code.

## Objective

Make ytdl-sub observable and operable with nothing more than what it already produces: the cron log, the download
archives and the video files, plus the Docker socket when it is offered. No change to the upstream image, no log
database, no ssh, no scraping of other hosts. Two images and one compose example are the whole deployment.

The product exists to be published for other ytdl-sub users; the project's creator liked the homelab prototype on
Discord in October 2026. The owner's homelab is the first deployment and the test bed, not the target: nothing in this
repository may assume it.

## Where it came from

A homelab had a log-watchdog container that reconnected gluetun when ytdl-sub printed a "Sign in to confirm" line,
and a Python collector plus a static page that pulled logs from VictoriaLogs and read the share and the containers
over ssh. Both only worked on that LAN. The agent replaces the watchdog (triggers) and the collector (it reads
locally); the dashboard replaces the page's collector.

## Decisions already made

- **Sidecar.** The ytdl-sub image is untouched. The only hook is `deploy/instance/cron.sh` installed as `/config/cron`, which
  prints a marker when a run starts and when it ends. Everything else is read from files and the socket. "Run now"
  and a one-channel check both run the wrapper through the socket, the check with `--match NAME` appended, which the
  wrapper forwards to ytdl-sub and names in its start marker; the agent also remembers the name it asked for, so a
  wrapper that forwards without naming still yields a run marked with the subscription.
- **Disk is the ground truth.** Archives and files give kept, last upload, counts, sizes and channel status. The log
  adds the per-channel verdict and the timings. Added and removed come from ytdl-sub's Download Summary when it prints
  one and from an archive diff when it does not (`Run.Source` is summary, archive or none).
- **Layered against ytdl-sub format changes.** Markers come from our wrapper, counts from the archive diff, and the
  summary-table parser is versioned with real samples in `testdata/`. When the format changes, runs and counts keep
  working and the per-channel verdict reads unchecked. Asking upstream for a machine-readable run summary is open.
- **Shares charge per round trip, not per byte.** The archive scan lists show folders instead of walking every
  season, stops descending at the first archive it finds (depth at most 3), measures only this instance's
  subscriptions, eight folders at a time. Several instances may share one library. Keep it that way: count directory
  listings when touching the scan.
- **gluetun is a provider, not a dependency.** Exit address and reconnect appear when `GLUETUN_API_URL` is set.
  Trigger actions are generic (gluetun-reconnect, restart:<container>, webhook:<url>, notify:<url>, log) and the old
  watchdog variables (TRIGGER_STRINGS, RESTART_TARGET, RESTART_COOLDOWN) still work.
- **A reconnect looks for an address that works, not for a different one.** A VPN region has a handful of servers, so
  "different from the last address" walks in circles among refused ones. The address a trigger leaves is remembered
  as refused for a day (`STATE_DIR/refused.json`), no reconnect settles on a remembered one, and a round that finds
  none pauses triggered reconnects for an hour instead of cycling on. The trigger itself waits for three lines in two
  minutes: one refusal happens on a good address too.
- **gluetun's address is not trusted to be there.** It comes from lookup services gluetun asks after each connect, and
  after many reconnects it reads empty while the tunnel works. The agent then asks `EXIT_PROBE` from inside the
  ytdl-sub container, through the socket, both for the card and to tell the address before and after a reconnect.
  With neither, a reconnect is one cycle and says the address is unknown.
- **Commands only with a token.** POST routes answer 403 while TOKEN is empty and 401 without the bearer. The
  dashboard proxies commands, so the browser never holds the token.
- **Subscriptions are read through the socket first** (`cat /config/subscriptions.yaml` inside the container), because
  the file may be bind-mounted from somewhere the agent cannot see; the file in CONFIG_DIR is the fallback.
- **Small.** One dependency (yaml.v3), standard-library HTTP, the page embedded and dependency-free.

## Layout

| Path | What |
|---|---|
| `cmd/agent`, `cmd/dash` | entry points; `ytdl-agent scan [-subs FILE] MEDIA_DIR` prints what a scan finds and how long the share takes |
| `internal/runlog` | cron log parser and tailer: markers, Download Summary rows and totals |
| `internal/archive` | archive discovery, file measurement, diff |
| `internal/subs` | subscriptions.yaml walker: presets, `= a \| = b` groups, URLs |
| `internal/actions` | triggers and actions |
| `internal/gluetun`, `internal/dockerx` | gluetun control server and Docker Engine API clients, no SDKs |
| `internal/agent` | config from the environment, the service (state machine, scans, persistence), the HTTP handler |
| `internal/dash` | polls agents, merges, serves the page and proxies commands; `web/` holds the page and its icon: mytview's play mark with the amber swapped for red (`favicon.svg`, measured from mytview's 512 px favicon master; the PNGs are rendered from it) |
| `internal/model` | the JSON shapes agent and dashboard share |
| `deploy/` | `instance/`: the compose example beside one ytdl-sub, gluetun optional, and the `cron.sh` wrapper; `dashboard/`: the dashboard's compose |
| `testdata/` | a real cron log sample and two subscriptions files (generic shapes, and a grouped file `scripts/fixture.py` writes) |
| `VERSION` | the release the tree is heading for; raising it on main makes the workflow build, tag and publish |
| `scripts/` | `dev.sh`, the dashboard from the tree over the agents named in the gitignored `local/.env` (or as the local image, or an agent over a fixture); `fixture.py`, a synthetic library, config and cron log to run agent and dashboard without ytdl-sub (the README screenshot; `FIXTURE_SEED` varies the data); `build.sh` for local images |

## Working on it

- `gofmt -l .` prints nothing; `go vet ./...` and `go test -race ./...` pass. A parser change comes with a sample in
  `testdata/` and a test.
- To try a dashboard change before committing: `scripts/dev.sh` runs it from the source on 127.0.0.1:8089 over the agents
  in `local/.env` (AGENTS, TOKEN; the folder is gitignored, so the owner's addresses stay out of the tree);
  `scripts/dev.sh image` does the same through the image `scripts/build.sh` builds, and `scripts/dev.sh agent DIR` runs an
  agent over a fixture when no instance is at hand.
- To try an agent change on a real host: `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./cmd/agent`, run
  `ytdl-agent scan` against the library first, then the agent on a loopback LISTEN with a throwaway STATE_DIR.
- The page: light and dark come from the same tokens, the palette passed the dataviz checks, and a layout change is
  rendered with headless Chrome at desktop and 500 px widths before it is called done.
- Images: `Dockerfile` builds either program (`--build-arg CMD=agent|dash`), `scripts/build.sh` does it locally, and
  `.github/workflows/ci.yml` tests on every push. A release is a commit on main that raises `VERSION`: the workflow
  pushes the multi-arch images as `ghcr.io/mytview/ytdl-dash` and `ghcr.io/mytview/ytdl-dash-agent` with its own
  token, then creates the tag `vX.Y.Z` and a GitHub release whose notes are the commit messages. A push that leaves
  `VERSION` at a tagged number releases nothing, so commits can land until one is worth shipping; pushes are
  released one at a time. No tags by hand. GHCR only, no
  Docker Hub and no registry secrets: the audience pulls ytdl-sub itself from GHCR, and a mirror added later costs two
  lines while one removed later breaks compose files. The repository is `github.com/mytview/ytdl-dash`, under the
  `mytview` GitHub organisation like mytview-server.
- The README is for users: no development notes there (they live here, and `scripts/fixture.py` and `scripts/build.sh` carry
  their own usage comments), the settings table shows the few that get set and folds the rest, and its two compose
  blocks are the services of `deploy/instance/compose.yaml` and `deploy/dashboard/compose.yaml` verbatim: a change
  to one goes to the other.
- Commit messages say what changed and why, in the style of `git log`.
- Nothing homelab-specific goes in this repository: no addresses, host names, container names or paths of the owner's
  LAN. Those live in `CLAUDE.local.md`, which git ignores.

## Status, 29 October 2026

Done and verified against a real instance: log replay and follow, the archive scan (24 subscriptions in 0.3 s over a
slow NFS share, 108 shows in 1.9 s), health and version through the socket, token-gated commands, dashboard merge
and proxy, light and dark rendering.

Prepared for publication on 28 October 2026: the tree and the test data carry nothing from the owner's LAN (the
subscriptions test file is the fixture's fictional list), both images build for amd64 and arm64, and the images were
run with Compose against `scripts/fixture.py` with a stand-in container on the socket: health, version, 401/403 and a
token-gated "run now" through the dashboard proxy. The git history before publication still held the owner's
subscriptions file and a LAN address, so the first public commit starts fresh.

Published: `v0.1.0` on 29 October 2026, public repository and public GHCR packages. `v0.1.1`, the same day, after
the first real deployment: runs no longer doubled after an agent restart (the saved history and the replayed log are
merged by start time, the saved copy winning when it carries archive-diff counts); the subscriptions are read again
through the socket every minute after a fallback, since the agent often starts before its container; HOST defaults
to the Docker host's name through the socket, not the agent container's id; the tailer's stop is lock-protected; the
header pluralises; one agent gets its card and the runs on the top row with the chart full width; the card's
actions sit in its header as icon buttons, labelled where the card is wider than 34rem; two compose files. `v0.1.2`
and `v0.1.3`: the card's actions drop to a bottom row in narrow cards, AGENTS takes bare URLs, host and version as a
footer, dashboard tests. `v0.1.4` (30 October): `/data/summary.json`, the fleet in one object for a home
dashboard's card. `v0.1.5` (31 October): a check of one channel from the list (`POST /api/run?sub=NAME`, the run
button before the channel's name).
`v0.1.6` (31 October): the agent probes the Docker socket again each minute when it did not answer at
start (an agent that booted before the daemon ran without run, stop, health and version until restarted, and its
channels had no check button); the page shows a check on its row (a spinner and "checking…" while the run is going,
the instance's other buttons disabled meanwhile, a refusal printed on the row), the card's Run button spins the same
way. After it, on main (1 November): the browser icon (mytview's play mark in red), `scripts/dev.sh` with the
gitignored `local/`, the page's footer with the dashboard's version and the agents' versions grouped, and releases cut
by the workflow when a commit on main raises `VERSION` instead of by a tag pushed by hand.

On main after `v0.1.8` (21 December 2026), from the first deployment: an instance whose region was refused almost
whole had reconnected about 700 times in three days and settled nowhere. It could not see its address (gluetun's
lookup failed on every connect after the first day), and while it still could, 48 of 52 reconnects had landed on an
address it had left as refused. Hence the two decisions above on reconnects, with tests for `internal/gluetun` over
a stand-in control server. Not yet run against a real tunnel.

Not done:

- Archive to subscription matching is exact equality between the archive file name and the subscription name. A
  renamed subscription shows as never downloaded under its new name. Accepted.

Ideas, in rough order:

- Ask ytdl-sub upstream for a machine-readable per-run summary.
- Flag library folders that no subscription owns. The agent already lists them during discovery; the dashboard would
  take the union of every agent's subscriptions, since instances can share a library. Judged premature for now.
- Dashboard authentication, if anyone wants it beyond a LAN.
- An "untracked" count per channel, files on disk minus archive entries: a preset change leaves the old layout's
  videos behind, which ytdl-sub never prunes, and the first deployment had 113 of them in one folder.
