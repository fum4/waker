# Configuration reference

waker reads one YAML file. It takes the first of these that is set:

1. `--config <path>`;
2. `$WAKER_CONFIG`;
3. `./waker.yaml`.

Unknown keys are errors, so typos fail loudly. `waker check` validates the file and reports every problem at once, each with its field path, e.g. `apps[1] (api).priority: 12 must be a number from 1 to 10`. A bad value inherited from `defaults` is reported once, at its real path (`defaults.idle: must be positive`). `waker check --effective` prints `trust_forwarded_headers`, the resolved `service:` and `update:` blocks and every app's resolved config, defaults applied. Relative paths (`state_dir`, `control_socket`, `branding.logo`, `pages.*`, `cwd`) resolve against the config file's directory, and `~/` is expanded.

**Sizes** are written like `512MiB`, `2GiB` or `768M`. A unit is required, and the single-letter units are binary too (`1G` = `1GiB`). **Durations** are Go durations: `10s`, `5m`, `1h30m`.

## Top level

| Key | Default | Meaning |
|---|---|---|
| `state_dir` | `$XDG_STATE_HOME/waker`, else `~/.local/state/waker` | Holds `modes.json` (runtime mode overrides), `peaks.json` (learned memory peaks), `self-heal.json` (when serve last rewrote its unit) and `update.json` (the last release check). Created 0700. |
| `control_socket` | `$WAKER_CONTROL_SOCKET`, else `$XDG_RUNTIME_DIR/waker/control.sock`, else `<state_dir>/control.sock` | The CLI's unix socket. Its directory is 0700 and the socket 0600. A `--system` service listens on `/run/waker/control.sock` (its `RuntimeDirectory`, via `WAKER_CONTROL_SOCKET`); when the file leaves this key out and nothing listens on the default, the CLI falls back to that socket, and `waker status` ends with the one it used. |
| `trust_forwarded_headers` | `false` | Whether incoming `X-Forwarded-For`, `X-Forwarded-Host` and `X-Forwarded-Proto` are kept. `false`: waker ignores them and writes its own from the request (the peer's address, the `Host`, `http`). `true`: when the immediate peer is loopback, waker keeps them and appends the peer to `X-Forwarded-For`; a non-loopback peer is never trusted. Turn it on only when every loopback client is a reverse proxy that sets these headers itself and drops what the visitor sent; a proxy that passes the visitor's own through (`cloudflared` does) makes them client-controlled ([behaviour § Forwarded headers](behaviour.md#forwarded-headers)). |
| `resources` | see below | Memory policy. |
| `service` | see below | How `waker service install` runs waker. |
| `update` | see below | Whether waker looks for newer releases. |
| `defaults` | – | App keys every app inherits; see below. |
| `apps` | required | One entry per app. |

## When changes apply

waker reads the file once, at start. There is no file watch and no SIGHUP.

| What you change | Applies |
|---|---|
| any app key, `defaults`, `resources`, `state_dir`, `control_socket`, `trust_forwarded_headers`, `update` | at waker's next start: `waker restart`, `systemctl --user restart waker`, a crash restart, a reboot |
| `service:` | at waker's next start, the same way: on start, waker rewrites a stale unit it wrote and reloads systemd, then exits once so the supervisor restarts it when `path`, `env` or `user` changed ([README § As a service](../README.md#as-a-service), "Changing it", says when it can't and logs the command instead). `waker restart` does it at once. On launchd, only `waker restart` (or `waker service install`) applies it. Until then, `waker check`, `waker status` and waker's startup log warn that the installed unit differs, with the command to run. |
| an app's mode or idle, at runtime | at once: `waker mode` / `waker reset` talk to the running daemon, and the override outlives restarts until reset |

## `service`

How `waker service install` writes and runs the unit (systemd) or job (launchd). Every key is optional. A flag of the same meaning (`--restart`, `--path`, `--system`, `--no-start`, `--run-as`) overrides the file and is saved into this block once the command succeeds, leaving the rest of the file as written; `--no-save` keeps it to one run, and a file with a `# managed: <tool>` header is never written ([README § Flags are saved](../README.md#flags-are-saved)).

| Key | Default | Meaning |
|---|---|---|
| `restart` | `always` | `always`: back after any exit the supervisor didn't ask for (systemd `Restart=always`; launchd `KeepAlive`). `on-failure`: only after a crash. `never`: your own supervisor restarts it. There is never a start limit. |
| `path` | `~/.local/bin` + the system PATH; with `system: true`, the system PATH alone | The service's PATH, where `start` and `stop` commands are found. The system PATH is `/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin`, plus `/opt/homebrew/bin` first on macOS. It is never the installing shell's PATH, so the unit doesn't depend on who installed it from where. Entries must be absolute; `~/` is expanded for a user service, and a system service refuses `~`. |
| `system` | `false` | `true`: a system service (root installs it; `/etc/systemd/system`, a LaunchDaemon) instead of a user one. |
| `start` | `true` | `false`: install and enable without (re)starting; the caller restarts, e.g. `systemctl --user try-restart waker`. |
| `env` | `{}` | Extra environment for waker and the apps it starts, e.g. `{NODE_ENV: production}`. `PATH` is refused: set `path`. |
| `user` | the installing user (`$SUDO_USER` under sudo) | The account a system service runs as. Only with `system: true`. |

`waker check --effective` prints the resolved block.

## `update`

Whether waker looks for newer releases, and whether it installs them. Without `auto` it never installs one by itself: `waker update` does ([README § Updating](../README.md#updating)).

| Key | Default | Meaning |
|---|---|---|
| `check` | `true` | Once a day, one GET of `https://releases.nomadware.io/waker/latest` (no identifiers sent), recorded in `<state_dir>/update.json`. A newer release is logged by `waker serve`, printed by `waker status` (from the last check), and shown as a dim stderr line after CLI commands succeed on a terminal (not as root). Only release builds check. `false`: never. `WAKER_NO_UPDATE_CHECK=1` in the environment turns it off whatever the file says. |
| `auto` | `false` | `true`: at `waker serve`'s start, at most once a day, install a newer release (verified, dry-run against this config, `waker.prev` kept) and re-execute into it. A new binary that rejects the config, or never reaches serving (its next start finds `waker.update-pending` beside the binary), is rolled back and its tag blocked. The outcome is in `update.json` and in `waker status --json` under `update`. `WAKER_NO_UPDATE_CHECK=1` turns it off too. |

`waker check --effective` prints the resolved block.

## `defaults`

Any `apps[]` key except `name`, `listen`, `upstream`, `start` and `stop` (they identify one app) can be set once here:

```yaml
defaults:
  idle: 10m
  priority: 4
  health: {path: /healthz}
  branding: {accent: "#5ad1ff", name: Example Co}
```

**Precedence:** the app's own value, then `defaults`, then the built-in default.

- **Scalars** (`idle`, `mode`, `priority`, …): the app's value wins.
- **Maps** (`health`, `branding`, `env`, `pages`) merge per key: an app with `branding: {accent: "#f36"}` keeps the default `name` and `logo`. In `health`, `path` and `command` are one choice: an app that sets either inherits neither. In `pages`, `bare` and a map don't merge: the app's value wins whole.
- **Lists** (`idle_ignore`, `depends_on`, `schedule`): the app's list replaces the default one; `[]` clears it. An app in mode `on` ignores an inherited `schedule`.

## `apps[]`

| Key | Default | Meaning |
|---|---|---|
| `name` | required | Lowercase letters, digits and dashes; unique. It is shown under the indicator on visitor pages. |
| `listen` | HTTP only | `host:port` that waker serves the app on; unique. Set together with `upstream`, or omit both for a worker. |
| `upstream` | HTTP only | `http(s)://host:port` where the app serves. Set together with `listen`, or omit both for a worker. |
| `start` | required | Argv list, run without a shell, in its own process group. It may stay in the foreground (it is the app), or exit 0 after handing off to a service manager. A non-zero exit before the app is healthy fails the boot. |
| `stop` | `[]` | Argv list run to stop the app. After it, whatever is left of the started process group gets SIGTERM, then SIGKILL after `stop_timeout`. With no `stop`, only the signals are used. |
| `stop_timeout` | `10s` | Bounds the stop command and the wait between SIGTERM and SIGKILL. |
| `cwd`, `env` | waker's | The working directory and extra environment for `start`, `stop` and the health command. |
| `health.path` | `/` for HTTP | GET on the upstream. Any status below 400 means up; redirects aren't followed and count as up. Not allowed for workers. |
| `health.command` | – | Argv instead of `path`; exit 0 means up. Required for workers. |
| `health.interval` / `health.timeout` | `1s` / `2s` | How often health is polled while booting (also while supervising a worker), and how long one probe may take. |
| `boot_timeout` | `600s` | A boot that isn't healthy by then fails. A failed boot answers "failed" for 120 s before the next request may retry. |
| `waiting` | `page` | What a browser gets while the app boots: `page` (the starting page at once) or `hold` (the request waits for the app, like a program's). Programs are always held; see [behaviour.md](behaviour.md#a-request-step-by-step). |
| `hold_timeout` | `60s`, or `boot_timeout` if shorter | How long a held request waits. Then a browser gets the failed page and a program 503 `{"state":"starting"}`; the boot carries on. Set explicitly, it may not exceed `boot_timeout`. |
| `mode` | `on-demand` for HTTP | `on`, `off` or `on-demand`. Workers must explicitly declare `on` (per app or through `defaults`). Bare `on` and `off` work: waker reads YAML 1.2, where they are strings. A YAML 1.1 tool (PyYAML, yq v3) that rewrites the file may turn them into `true` / `false`; `waker check` then says which one to write back. |
| `idle` | `30m` | On-demand only: stop after this long without activity. |
| `idle_ignore` | `[]` | Exact paths (query excluded) that are neither activity nor a reason to wake, e.g. a version poller. |
| `heartbeat` | `true` | Inject the heartbeat script into the app's HTML pages. |
| `priority` | `5` | A number from 1 (lowest) to 10 (highest); fractions are allowed (`7.5`). It decides headroom and who may evict whom. |
| `memory` | – | The declared need. The learned peak raises it. |
| `memory_source` | `proctree` on Linux, `none` on macOS | Where the peak is learned from: `proctree` (RSS of the started process tree from `/proc`, sampled every 5 s; Linux only), `systemd` (needs `systemd_unit`; reads the unit's `MemoryPeak`; Linux only), or `none`. On macOS only `none` is accepted, so declare `memory` there (else the need is 1024 MiB). |
| `headroom` | – | An absolute headroom for this app, replacing the curve. |
| `evictable` | `true` | `false` means this app is never evicted. |
| `branding` | see below | The look of this app's visitor pages; usually set once in `defaults`. |
| `pages` | built-in | Your own HTML file per visitor page, or `bare` for status and headers only; see below. |
| `depends_on` | `[]` | Apps woken before this one and kept up while it is; see below. |
| `schedule` | `[]` | Windows that keep the app on, whatever its mode: a list of `{cron, for}`; see below. |

## Portless workers

There is no `kind` key. Both `listen` and `upstream` present means an HTTP app;
both omitted means a worker. Exactly one is an error: add its partner for HTTP,
or remove it for a worker. HTTP defaults and listener-conflict handling are
unchanged.

```yaml
apps:
  - name: queue-worker
    mode: on
    start: [./bin/queue-worker, run]
    health:
      command: [./bin/queue-worker, health]
      interval: 5s
      timeout: 2s
    memory: 256MiB
```

Replace these commands with your worker's start and real readiness check.
Workers require `health.command`; `health.path` is invalid, including one
inherited from `defaults`. An app-level command replaces an inherited path.
No default HTTP probe, listener, proxy, visitor pages or heartbeat is created.
Presentation settings (`branding`, `pages`, `waiting`, `hold_timeout`,
`heartbeat`) have no effect on a worker; shared page files aren't loaded for it.

Workers start automatically in `on`. Health is checked every `health.interval`;
an unhealthy worker waker started is stopped before restarting. A failed boot
is cleaned up and retried after the normal 120-second boot cooldown; a memory
refusal is retried on the next health interval. Boot and health timeouts still
apply. Memory admission, sampling, learned peaks, dependencies and orderly
shutdown use the same lifecycle as HTTP apps. As with other `on` apps, workers
are never idle-stopped or evicted.

`waker mode queue-worker off` persists an operator pause;
`waker reset queue-worker` clears it and restores declared `on`.
Runtime `on` is also allowed. `on-demand` is rejected without changing the
current override. Stored `on-demand` overrides are logged and ignored at
startup, so a worker never waits for a request it cannot receive. Valid stored
`off` overrides survive restart. `waker status` includes workers with empty
listen/upstream values in JSON and a `worker` label in text. The control
socket's `GET /health` lists only actual HTTP listeners, so a healthy
worker-only daemon has an empty listeners list.

## `resources`

All keys are optional. The defaults are the linear curve and lower-priority eviction.

```yaml
resources:
  headroom:
    curve: linear        # linear | table | fixed
    max: 5120MiB         # linear: headroom at priority 1
    min: 512MiB          # linear: the floor
    # table: {1: 4GiB, 2: 3GiB, …, 10: 256MiB}   # table: all ten keys
    # value: 1GiB                                # fixed
  reserve: 0             # kept free on top of every app's headroom
  available_source: meminfo   # meminfo on Linux · vm_stat on macOS (the default for each)
  eviction:
    enabled: true
    policy: lower-priority    # lower-priority | lower-or-equal | never
    order: priority-then-idle # priority-then-idle | idle-then-priority
    protect: [db]             # app names never evicted
```

**The boot rule:** an app boots only if available memory ≥ `need + headroom + reserve`.

**Available memory** comes from `available_source`, which defaults to the host's one source; `waker check` rejects the other:

| Value | Platform | Reads |
|---|---|---|
| `meminfo` | Linux | `MemAvailable` from `/proc/meminfo`. |
| `vm_stat` | macOS | `/usr/bin/vm_stat` (5 s timeout): pages free + file-backed + purgeable, times its page size. That is Activity Monitor's free memory plus "Cached Files". Inactive pages are left out because they include app memory macOS must compress to reclaim; MemAvailable leaves that out too. |

- **`need`** is `max(memory, learned peak)`, or 1024 MiB when neither is known.
- **The linear curve** is `max(min, max × (10 − p) / 9)`, rounded down to MiB. With the defaults:

  | p1 | p2 | p3 | p4 | p5 | p6 | p7 | p8 | p9 | p10 |
  |---|---|---|---|---|---|---|---|---|---|
  | 5120 | 4551 | 3982 | 3413 | 2844 | 2275 | 1706 | 1137 | 568 | 512 |

  A fractional priority uses the formula directly, e.g. p7.5 gives 1422.
- **The table curve** interpolates linearly between neighbouring integer keys.

**Eviction**, when memory is short:

1. waker picks candidates: apps it started that are `on-demand`, up, with nothing in flight, not protected, not kept up by a [dependent](#depends_on-per-app-or-in-defaults), and of a lower priority (or equal, under `lower-or-equal`).
2. If stopping all of them couldn't cover the shortfall, nothing is stopped and the visitor sees "busy".
3. Otherwise it stops them one at a time in the configured order, re-measuring after each, and boots as soon as there's room.

`on`-mode apps, and apps inside a [schedule](#schedule-per-app-or-in-defaults) window, are never evicted.

## `branding` (per app, or in `defaults`)

| Key | Default | Meaning |
|---|---|---|
| `logo` | a neutral built-in mark | An SVG or PNG file, read at start and served at `/__waker/logo`. |
| `accent` | `#c6ff4a` | The `#rgb` / `#rrggbb` colour of the starting indicator. |
| `name` | – | Your brand: the logo's alt text. |
| `contact` | – | Where visitors can reach you: a plain email address (`hello@example.com`, linked as `mailto:`) or an `https://` URL with a host (linked, shown without the scheme). When set, the offline, failed and down pages invite visitors to drop you a line there; unset, they don't mention it. Anything else fails `waker check`, naming the key (`apps[0] (web).branding.contact: "http://…" is not an email address or an https:// URL`, or `defaults.branding.contact: …` when inherited). Emails allow letters, digits and `._%+-` before the `@`; URLs may not contain spaces, quotes, `<`, `>` or credentials. |

## `pages` (per app, or in `defaults`)

Replace any of the built-in visitor pages with your own HTML file:

```yaml
pages:
  starting: ./pages/starting.html   # starting | offline | busy | failed | down
  offline: ./pages/offline.html     # pages you leave out stay built-in
```

Each file is read once at start. `waker check` fails if one is missing, unreadable, a directory or over 1 MiB, naming the key (`apps[0] (web).pages.starting: open …: no such file or directory`, or `defaults.pages.starting: …` when inherited). A custom page is served with the same status and headers as the built-in one (503 or 502, `text/html`, `no-store`, `noindex`).

Four placeholders are replaced, HTML-escaped; nothing else in the file is touched (it is not a template):

| Placeholder | Becomes |
|---|---|
| `{{name}}` | The app's name. |
| `{{logo}}` | `/__waker/logo`, the app's `branding.logo`. |
| `{{accent}}` | `branding.accent`, else `#c6ff4a`. |
| `{{contact}}` | `branding.contact` as written (an email or an `https://` URL), else empty. Build the link yourself, e.g. `<a href="mailto:{{contact}}">`. |

```html
<!doctype html><html><head><meta charset="utf-8"><title>{{name}} is starting</title></head>
<body style="background:#111;color:#eee">
  <img src="{{logo}}" alt="" width="48">
  <h1 style="color:{{accent}}">Waking {{name}}…</h1>
</body></html>
```

**The starting page opens the app by itself:** waker inserts `<script src="/__waker/wait.js" defer></script>` before its last `</body>` (or at the end), unless the file already loads `/__waker/wait.js`. When the boot fails or is refused, the script reloads once, so the visitor gets that state's page. Other pages get no script.

**`pages: bare`** drops every page and JSON body for the app: visitors get the status code and headers alone (`Content-Length: 0`, `Cache-Control: no-store`, `X-Robots-Tag: noindex`, `Retry-After` on 503). `/__waker/*` still answers. Use it when something in front of waker renders its own error pages.

## `depends_on` (per app, or in `defaults`)

The apps this one needs, by name:

```yaml
apps:
  - name: api
    depends_on: [db, cache]
```

Waking `api` wakes `db` and `cache` first, and they stay up while `api` is; see [behaviour.md § Dependencies](behaviour.md#dependencies). Any configured app may be named, listening or not. `waker check` rejects, naming the key:

- an unknown app (`apps[0] (api).depends_on[1]: "ghost" is not a configured app`);
- the app itself, or a name listed twice;
- a cycle, reported once (`apps[0] (api).depends_on: cycle api → db → api`).

Set in `defaults`, the list applies to every app, and an app named in it drops itself from its inherited copy: `defaults: {depends_on: [db]}` makes every app but `db` need `db`. An app's own list naming itself is still an error.

## `schedule` (per app, or in `defaults`)

Windows during which the app is `on` (booted, no idle stop, never evicted), whatever its declared mode. Outside them it is its declared mode again. Weekdays, 09:00 to 18:00 local time:

```yaml
apps:
  - name: crm
    mode: on-demand
    schedule:
      - {cron: "0 9 * * 1-5", for: 9h}                           # weekdays 09:00–18:00
      - {cron: "CRON_TZ=America/New_York 0 9 * * 1-5", for: 2h}  # plus 09:00–11:00 in New York
```

| Key | Meaning |
|---|---|
| `cron` | A standard 5-field cron spec (minute hour day-of-month month day-of-week), or `@hourly`, `@daily`, `@weekly`, `@monthly`, `@yearly`. Each fire time opens a window. It is read in waker's local time, unless it starts with `CRON_TZ=Area/City `. |
| `for` | How long each window lasts: positive, at most `168h` (a week, the longest period a cron repeats on reliably; anything longer is mode `on`). |

Windows that overlap or touch merge, across entries too. A window open when waker starts boots the app at once. Precedence and transitions are in [behaviour.md § Schedules](behaviour.md#schedules). `waker check` rejects, naming the key (`defaults.schedule[0].cron` when inherited):

- a bad spec (`apps[0] (crm).schedule[0].cron: "0 9 * *": expected exactly 5 fields`), one that never fires (`0 0 30 2 *`), or `@every`, which counts from whenever it is asked and so has no fixed windows;
- unknown keys in an entry, and a `for` out of range;
- a schedule on an app whose own mode is `on`, where it can't do anything. An app in mode `on` simply ignores a `schedule` inherited from `defaults`.

**Daylight saving.** A window opens at its local wall time on transition days too (`0 9 * * *` opens at 09:00). A fire time the spring-forward skips (`30 2 * * *` in New York) doesn't happen that day: there is no window until the next day's 02:30. One in the repeated hour of the fall-back fires twice, and the two windows merge. To avoid both, keep fire times out of 01:00–03:00, or use `CRON_TZ=UTC`.
