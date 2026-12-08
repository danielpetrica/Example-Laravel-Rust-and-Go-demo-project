# laravel-compiled-deploy-example

A companion repository for the article *"Laravel without PHP: what the Rust and Go betas change about deployment"* on [danielpetrica.com](https://danielpetrica.com).

It contains the deployment artifacts only — Dockerfiles for a single-binary runtime image and a Compose topology that runs **one image in four roles** (web, worker, scheduler, migrations). Bring your own Laravel Rust or Laravel Go application created with:

```bash
laravel new my-app --go      # or --rust
```

All numbers in `docs/measurements.md` were measured on 2026-12-06 against Laravel Rust 0.2.0 / Laravel Go 0.2.0 (beta), rustc 1.100.1, Go 1.27.4, Node 24.

## Where the application code lives

This repository is the **deployment layer only**. It deliberately contains no application source: the Dockerfiles build whichever Laravel Rust or Laravel Go application directory you point them at, and the Compose file runs the resulting image in four roles.

The measurements and smoke tests in `docs/measurements.md` were produced against the ten reference applications in the companion catalogue repository, which is not public yet: five app types (`landing`, `crm`, `booking`, `portal`, `helpdesk`), each implemented twice, under `apps/go/*` and `apps/rust/*`. That is roughly 37k lines of Rust and 45k lines of Go, with 685 test functions in source and 65 Inertia screens.

How they were used here:

- `apps/go/landing` was the build context for `Dockerfile.go`; the resulting image served `/`, `/services`, `/journal`, `/work`, `/about` and `/contact` with HTTP 200 against the app's seeded database.
- `apps/rust/landing` was the source of the release binary and assets copied into the distroless image; it served `/` with HTTP 200 on distroless Debian 13 with no loader warnings.

To build your own:

```bash
# context = the application directory (the one with go.mod / Cargo.toml)
docker build -f Dockerfile.go   -t my-app:local /path/to/your-app
docker build -f Dockerfile.rust -t my-app:local --build-arg APP_BIN=my-app /path/to/your-app
```


## The idea

Both compiled runtimes build one self-contained executable. The executable is the application: the HTTP server, the queue worker, the scheduler and the console all live in the same file and are chosen by the first argument.

| Role | Command | Notes |
| --- | --- | --- |
| web | `/app/app` | serves HTTP on `SERVER_PORT`; health at `/up` |
| worker | `/app/app queue:work --concurrency=2` | same binary, separate process |
| scheduler | `/app/app schedule:work` (or cron `./app schedule:run`) | guide's production pattern is a cron line |
| migrate | `/app/app migrate --force` | migrations are compiled into the binary |
| ops | `/app/app queue:restart` | cycles workers after a deploy |

Because there is nothing to interpret at runtime, the image can be tiny and has no interpreter, extensions or PHP. With an **external database, Redis and object storage**, the container holds no state at all.

## Files

| File | What it is |
| --- | --- |
| `Dockerfile.go` | multi-stage build for Laravel Go → `scratch` (static binary, ~55 MB image) |
| `Dockerfile.rust` | multi-stage build for Laravel Rust → distroless (glibc-matched builder, ~120 MB image) |
| `compose.yml` | Postgres + one image in four roles, with a one-shot migration step |
| `.env.example` | the environment the roles need |
| `scripts/smoke.sh` | build + boot + curl `/up` + run one bounded worker |
| `docs/measurements.md` | the measured image sizes, cold starts and the glibc pitfall |

## Build

Go (context = your application directory):

```bash
docker build -f Dockerfile.go -t example/app-go:local "$APP_DIR"
```

Rust (set the Cargo binary name if it is not the package default):

```bash
docker build -f Dockerfile.rust --build-arg APP_BIN=my-app -t example/app-rust:local "$APP_DIR"
```

Frontend assets are built inside the image (Node stage), so `npm run build` is not a prerequisite on the host.

## Run

```bash
cp .env.example .env          # set APP_KEY and DATABASE_URL
# generate a key in the app directory:
#   ./app key:generate --show     (Go)
#   cargo run -- key:generate --show   (Rust)
docker compose --env-file .env up -d
curl -fsS http://localhost:8080/up
```

`docker compose up` starts Postgres, a one-shot `migrate` service, the web process and one queue worker; `schedule:work` runs the scheduler in a fourth container. The guide's production pattern for the scheduler is a single cron line calling `./app schedule:run` every minute — `schedule:work` is the single-container shortcut.

## What still has to exist beside the binary

The binary is self-contained as *code*, but the framework still reads a few directories:

- `public/build/` — the Vite bundle served as static files. Either keep it in the image (this example copies it from the asset stage), or serve it from a CDN/reverse proxy and keep the image to the binary only.
- `resources/views/` — **Rust only** (root view + mail templates) unless you compile them in with `laravel::embed!("resources/views")`. Go embeds its views in the binary.
- `storage/` — writable directory for logs/uploads. With external object storage and stdout logs you can mount an empty `tmpfs`; the example creates empty directories for portability.
- `.env` **or** environment variables — production should use real environment variables, not a `.env` file.

## Gotchas this example encodes

1. **glibc must be >= 2.39 for Rust.** Measured: a `rustc 1.100.1` binary references
   `GLIBC_2.39` weak symbols; a build on Debian 12 and a build on Debian 13 produced
   byte-identical binaries, so building on an older distro does not lower the requirement
   (it comes from the toolchain's prebuilt standard library). Running it on Debian 12 /
   distroless bookworm prints `weak version 'GLIBC_2.39' not found`. This file therefore uses
   `gcr.io/distroless/cc-debian13` (glibc 2.41), verified clean: no loader warnings, HTTP 200.
   Alternatives: static musl binary with `scratch`, or an older Rust toolchain.
2. **Go must be `CGO_ENABLED=0`.** The framework's SQLite driver is pure Go, and the
   PostgreSQL (pgx) and MySQL drivers are pure Go too, so a fully static binary is possible.
   Without `CGO_ENABLED=0` you would need a glibc runtime base.
3. **CA certificates and tzdata.** `scratch` and distroless have no CA bundle. The Go Dockerfile
   copies `/etc/ssl/certs/ca-certificates.crt` from the build stage; if your app uses named
   time zones, copy `/usr/share/zoneinfo` too. Distroless/cc already ships certificates but
   has a minimal zoneinfo.
4. **Healthchecks live outside the image.** `scratch` has no `curl` or shell, so
   Compose/Kubernetes healthchecks must be HTTP probes performed by the orchestrator/proxy
   (Traefik, k8s livenessProbe, uptime monitor), not in-container commands.
5. **Workers run the code they started with.** On deploy, restart the server *and* the
   workers, run `./app queue:restart` so workers finish the current job and exit, and run
   `./app schedule:interrupt` so an in-flight `schedule:run` stops repeating tasks on the old
   binary. Both signals travel through the shared cache store, so keep that store on
   database/Redis.
6. **`CACHE_STORE=file` does not exist.** Valid stores: `memory`, `database`, `redis`,
   `failover`, `discard`. The app refuses to boot otherwise. `memory` is per process, so use
   `database`/`redis` for anything shared between web, worker and scheduler.
7. **One image, many processes — not one process.** The image is shared, but each process
   boots the application independently: separate memory, connection pools, in-process ticks
   and `CACHE_STORE=memory`. Use shared stores for anything that must be shared.
8. **Deploy pulls images; it never builds.** Build once in CI, tag by commit, let production
   pull. Same rule as the guide's *Build once, ship fast* page.
9. **The scheduler is a cron line in production** — one entry running `./app schedule:run`
   per minute, not a long-lived daemon. `schedule:work` is the single-container shortcut.

## Measured, not theorised

These are the images built from the Dockerfiles in this repo, against the real application,
not extrapolated:

| | Go | Rust |
| --- | --- | --- |
| production binary | 40.2 MB (static, stripped) | 64.6 MB (release, glibc) |
| runtime image (reported) | 54.6 MB | 127.5 MB |
| runtime image (rootfs) | 40.0 MB | 92.3 MB |
| process start → first 200 | ~0.4–0.9 s | ~0.7–1.1 s |
| sequential request overhead | ~3–4 ms | ~5–6 ms |

Verified end-to-end: the Go image boots and answers `/up` → 200, and the Rust image serves
`/` → 200 on distroless Debian 13 with no loader warnings. Full commands and caveats:
[`docs/measurements.md`](docs/measurements.md).

## License

MIT. Copy the Dockerfiles, the Compose topology and the smoke script into your own projects. See [LICENSE](LICENSE).

The reference applications this example accompanies are source-available under PolyForm Noncommercial 1.0.0. This deployment example is deliberately permissive so it can be reused as boilerplate.
