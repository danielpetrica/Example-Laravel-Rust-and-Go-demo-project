# Measured numbers (2026-12-06)

All measurements were taken on one 12-core shared host (Fedora), Docker 29.8, against the
catalogue's landing application built with **Laravel Rust 0.2.0** and **Laravel Go 0.2.0**
(beta), rustc 1.100.1, Go 1.27.4, Node 24. The point of these numbers is the *order of
magnitude*: a compiled Laravel app is a ~40–65 MB binary, and a minimal runtime image is
~55–130 MB, not a ~500 MB–1 GB PHP image.

## Runtime images built from the example Dockerfiles

Both images were built end-to-end from the Dockerfiles in this repository against the real
application and booted successfully:

| Image | Base | Content | Reported | Root filesystem |
| --- | --- | --- | --- | --- |
| Go | `scratch` | 40.2 MB static binary + 1.5 MB assets + empty storage + CA bundle | 54.6 MB | 40.0 MB |
| Rust | `gcr.io/distroless/cc-debian13` | 64.6 MB release binary + assets + views + storage | 127.5 MB | 92.3 MB |

With a Debian 12 / distroless bookworm base the Rust image is a little smaller
(122.0 MB / 88.5 MB) but the loader warns about a missing GLIBC version (see below), so this
example deliberately pays ~5 MB for a correct runtime.

Method:

```bash
docker build -f Dockerfile.go -t app-go "$APP_DIR"
docker build -f Dockerfile.rust --build-arg APP_BIN=landing -t app-rust "$APP_DIR"

# reported vs actual root filesystem
docker image inspect -f '{{.Size}}' app-go
id=$(docker create app-go); docker export "$id" | wc -c; docker rm "$id"
```

Verified behaviour: `GET /up` → 200 on the Go image; `GET /` → 200 with a full Inertia render
on the Rust image; `docker exec … /app/app list` lists `serve`, `queue:work`,
`queue:restart`, `schedule:run`, `schedule:work`, `schedule:interrupt`, `migrate`,
`reverb:start` from the same file.

## Cold start (prebuilt binary, container start included)

| | Go | Rust (debug binary) |
| --- | --- | --- |
| process start → `/up` 200 | ~0.4–0.9 s | ~0.7–1.1 s |
| first page after boot | +20–73 ms | +74–388 ms (first DB/pool warm-up) |

There is no per-request bootstrap after that; the process stays resident and serves until
SIGTERM (see the article's Octane comparison).

## Same binary, four roles (verified)

```
$ /app/app list
  serve                        Serve the application
  queue:work                   Process jobs on the queue
  queue:restart                Restart queue workers
  schedule:run                 Run due scheduled tasks
  schedule:work                Run the scheduler every minute
  schedule:interrupt           Interrupt the current scheduler run
  migrate                      Run the pending migrations
  reverb:start                 Start the Reverb server
```

The running web container is `docker-init -- /app/app`; the worker role is the same file run
as `/app/app queue:work`, the scheduler as `/app/app schedule:run` (cron) or
`/app/app schedule:work` (single-container convenience). Same image digest, different
`command:`.

## The glibc pitfall (measured)

Measured facts, in order:

1. `rustc 1.100.1` binaries reference **GLIBC_2.39** weak symbols (`readelf --version-info`).
2. A release build on Debian 12 (`rust:1.100-bookworm`, glibc 2.36) and a build on Debian 13
   (`rust:1.100-slim`, glibc 2.41) produced **byte-identical binaries** (same sha256). The
   requirement comes from the toolchain's prebuilt standard library, not the builder distro,
   so "build on an older distro" does not fix it.
3. Running either binary on a glibc 2.36 runtime prints:

```
/app/app: /lib/x86_64-linux-gnu/libc.so.6: weak version `GLIBC_2.39' not found (required by /app/app)
```

It still served HTTP 200 (weak symbol), but that is a latent ABI hazard.

**Resolution used here:** run on a glibc >= 2.39 base, `gcr.io/distroless/cc-debian13`
(glibc 2.41). Verified: no loader warnings, HTTP 200. Alternatives: build a static musl
binary and use `scratch` (needs a musl C toolchain for sqlite/ring), or pin an older Rust
toolchain whose std targets older glibc.

Go avoids the class of problem entirely with `CGO_ENABLED=0`; the framework's SQLite driver
is pure Go, and pgx/mysql are pure Go. The Go image has no libc at all.

## Other deployment facts learned while building this

- **`CACHE_STORE=file` does not exist** in these frameworks. Valid stores are `memory`,
  `database`, `redis`, `failover`, `discard` (checked at boot: the app exits with a clear
  error otherwise). `memory` is per process, so use `database`/`redis` when several processes
  must share it.
- **`schedule:interrupt` is the scheduler's `queue:restart`.** A `schedule:run` started before
  a deploy keeps repeating sub-minute tasks on the old binary until the minute ends; call
  `./app schedule:interrupt` after replacing the binary, and keep the cache store shared
  (database/Redis) because the signal travels through it.
- **`queue:restart` needs a shared cache store** for the same reason.
- **Sessions default to the database** and therefore write once per request. On SQLite that
  produces `database is locked` under concurrency (~500 errors at 32 clients); cookie sessions
  removed the bottleneck (~297 → ~1,690 req/s on the Go landing app). On Postgres this is far
  less of an issue, but the write-per-request is still real.
- **Robots and sitemap, healthchecks, and log destinations** are the same as any app: `/up` for
  liveness, HTTP probe from the proxy/orchestrator (no curl inside `scratch`), logs to stdout
  or a mounted volume.

## Reference workload numbers (for context)

From the full catalogue benchmark (five apps, release builds, 32 concurrent clients,
`SESSION_DRIVER=database`, SQLite, single shared host):

| | Go | Rust |
| --- | --- | --- |
| requests/sec (median) | 421–499 | 132–154 |
| p50 latency | 52–59 ms | 161–194 ms |
| RSS under load | 23–25 MiB | 42–61 MiB |
| release binary | ~54–56 MB | ~62–66 MB |

Switching the same Go landing app from database sessions (~297 req/s) to cookie sessions
(~1,690–1,770 req/s) showed the session write, not the framework, was the bottleneck. Treat
these as behaviour of this stack on this host, not a language ranking; the publishers' 18x
figure compares a PHP JSON API workload.
