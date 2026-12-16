# Deployment

exemplar runs as one server process with a SQLite database and a blob
directory, both under `data/`. It anonymises real data with its built-in
detector; it can call a Presidio Analyzer service instead
(`anonymiser.detector = "presidio"`), or as well (`"combined"`), see
[anonymisation.md](anonymisation.md#detectors)). The repository ships three
ways to run it:

| File | For |
|------|-----|
| [`Dockerfile`](../Dockerfile) | The exemplar image, on its own |
| [`docker-compose.yml`](../docker-compose.yml) | exemplar on one machine, with Presidio beside it if you choose |
| [`exemplar.nomad`](../exemplar.nomad) | exemplar on a Nomad cluster, with Presidio beside it if you choose |

Whatever runs it:

- **One instance per database.** SQLite takes one server. Never run two
  against the same `data/`, and never scale the service up.
- **Plain HTTP.** exemplar has no TLS of its own. Both setups listen on
  this machine (or the cluster network) only; to share it, put a TLS proxy
  (Caddy, Traefik, nginx) in front.
- **Presidio, if you run it, stays private.** Real data goes to it, so it is
  never published: only exemplar reaches it.
- **The anonymisation key** turns on ingest of real data and linked fakes.
  The anonymise tool works without it. Every fake is derived from it, so
  keep it safe and keep it the same: a new key means new fakes. See
  [anonymisation.md](anonymisation.md).
- **`data/` holds real-derived data** in quarantine, and backups of it do
  too. Treat the volume and its backups accordingly.

Configuration is `exemplar-config.toml` in the image, overridden by the
environment variables in [cli.md](cli.md) (`SERVER_PORT`, `ANON_DETECTOR`,
`PRESIDIO_URL`, `MAX_INGEST_MB`…). The key comes from `EXEMPLAR_ANON_KEY` or a key file
(`ANON_KEY_FILE`, mode 600).

Size the server's memory for its uploads. An ingest or anonymise run holds
its whole upload in memory while it works, and parsing a document takes
several times more, so a large upload can need hundreds of MiB, and a PDF
is read by an engine of its own that may use up to 512 MiB more. At most
`storage.max_concurrent_runs` runs (`MAX_CONCURRENT_RUNS`, default 2) are
held at once; the rest get `429` before their upload is read. Record
generations have as many slots of their own; each holds at most 32 MiB of
records with what they are built from. Keep `max_ingest_mb` and
`max_concurrent_runs` small enough for the memory you give exemplar, or
give it more.

With Presidio, give it one worker per run. A run sends one detector call at a time,
and one Presidio worker answers one call at a time, so with a single worker
(Presidio's own default) every run waits on the others and more runs add
nothing. Both setups give Presidio as many workers as exemplar holds runs
(4 by default). Each worker loads its own model, about 768 MiB of memory.
On one machine, with small documents, 4 runs and 4 workers anonymised about
four times as many files a minute as 1 worker: around 5,300 emails or 2,700
Word documents a minute, against 1,300 and 660. PDFs are bound by exemplar's
CPU instead (about 300 ms and most of a core each, about 800 a minute with
4 runs).

## Record schemas on a deployed server

A team's own record schemas reach a running server in one of two ways:

- **Through the API**, by an admin, from anywhere: `exemplar schemas add
  ticket.toml` (`update`, `remove`, and `show` to fetch one back). The
  server checks the file, keeps it in the database (so backups hold it) and
  generates from it at once, with no restart. Use it for schemas that
  change as a team works.
- **As files on the server**, in a directory that `RECORD_SCHEMAS_DIR`
  points at, read when the server starts: a restart picks up a change, and
  a file with a mistake stops the server. Use it for schemas that belong
  with the deployment, or to replace a built-in one, which the API cannot.
  In Compose or Nomad, put the files in the data volume (for example
  `/app/data/schemas`) and set `RECORD_SCHEMAS_DIR` to that path.

Files come first: an API schema cannot take a built-in's or a file's name,
and if a file later takes an API schema's name, the server starts with the
file's, warns, and lists the API one with the reason it is not loaded until
an admin removes it. See [generation.md](generation.md#schemas-added-through-the-api).

Anyone can also send a schema with a single request
(`exemplar generate --schema-file`) or generate with none
(`exemplar generate --local`); neither needs an admin.

## Working with a deployed server

Everything an admin does, reviewing included, goes through the API: the
`exemplar` CLI on their own machine, pointed at the server, does it. Only
`bootstrap`, `backup` and `restore` open the database directly, so they run
beside it (`docker exec`, `docker compose exec`, `nomad alloc exec`).

```bash
export EXEMPLAR_SERVER=https://exemplar.example.internal
export EXEMPLAR_API_KEY=exm_...   # an admin key, from bootstrap or `exemplar keys`
```

The server can instead go in `~/.config/exemplar/exemplar-config.toml`
(`[client] server = "…"`), so every shell has it; see
[cli.md](cli.md#config-file).

Real data in, reviewed fixtures out:

```bash
# Ingest from this machine: the server anonymises, so the anonymisation key
# never leaves the deployment.
exemplar ingest inbox-2025 ./mail --batch inbox-2025-01

# Review what is waiting: each fixture opens on this machine (an .eml in
# your mail client), you approve, reject or skip it, and its copy is deleted
exemplar review inbox-2025

# Copy the approved ones into a global dataset
exemplar promote inbox-2025 --name inbox --description "Reviewed anonymised emails"
```

`review` keeps its copies in a private temporary directory and deletes
them as it goes. A fixture you download yourself (`fixtures download`) is
anonymised but not yet reviewed: keep it on your machine and delete it once
reviewed. There is no web UI, and a test mail server (Mailpit, smtp4dev) is
no preview either, since unreviewed real-derived emails are never sent. The
workflow is in [anonymisation.md](anonymisation.md).

Reach the server over HTTPS, through a proxy of your choice (see
[Behind a reverse proxy](#behind-a-reverse-proxy)), or over a network you
trust end to end: an admin key and real data in quarantine travel on the
connection.

## Behind a reverse proxy

Which proxy fronts exemplar is up to you; whatever it is, it has to:

- **terminate TLS**, since an admin key and real data in quarantine travel
  on the connection, and exemplar itself speaks plain HTTP;
- **allow long, large uploads**: a body up to `storage.max_ingest_mb`
  (default 200 MiB), and up to an hour per request (exemplar ends one that
  moves no bytes for two minutes);
- **not cache**: responses include quarantined fixtures.

It finds the server at `EXEMPLAR_BIND:EXEMPLAR_PORT` with Docker Compose
(set `EXEMPLAR_BIND` to an address the proxy can reach). On Nomad the job
registers the `exemplar` service with Nomad's service discovery, at the
client's address and a port Nomad picks, so a proxy that reads Nomad
services, or renders its config from them with a Nomad template, follows
the allocation when it moves; one that needs a fixed address can have it
from a `static` port (`port "http" { static = 8080 to = 8080 }`).

## Docker image

Each release publishes a signed multi-arch image (`linux/amd64`,
`linux/arm64`) to `ghcr.io/martinsuchenak/exemplar`, tagged with the
version, the minor version (`0.2`) and `latest`:

```bash
docker run -d --name exemplar -p 127.0.0.1:8080:8080 -v exemplar-data:/app/data ghcr.io/martinsuchenak/exemplar:latest
docker exec exemplar exemplar bootstrap   # prints the first admin key, once
```

Or build it from a checkout with `task docker` (the `Dockerfile`; releases
use `Dockerfile.release`, which copies in the release binaries). Verify a
published image with `cosign verify ghcr.io/martinsuchenak/exemplar:<version>
--certificate-identity-regexp 'https://github.com/martinsuchenak/exemplar/'
--certificate-oidc-issuer https://token.actions.githubusercontent.com`.

- The image runs `exemplar serve` as user `app`, UID 10001. A named volume
  just works; a host directory mounted at `/app/data` must be writable by
  that UID (`chown 10001:10001 /srv/exemplar/data`).
- `exemplar` is on the image's `PATH`, so any command runs inside it:
  `docker exec exemplar exemplar backup --output /app/data/backup.tar.gz`.
- A health check polls `/health`.
- Extra profiles or record schemas: mount a directory and point
  `ANON_PROFILES_DIR` or `RECORD_SCHEMAS_DIR` at it, and restart. Record
  schemas can instead be added through the API, with no restart; see
  [Record schemas on a deployed server](#record-schemas-on-a-deployed-server).
- `.dockerignore` keeps `tmp/`, `data/`, `.env` and key files out of the
  build, so no local data reaches an image.

## Docker Compose

`docker-compose.yml` runs exemplar, with the database in a named volume, and
Presidio beside it only with the `presidio` profile. A setup from before
0.7 that relied on Compose starting Presidio now runs the native detector
until you add the two settings below; the server's log names its detector at
start.

```bash
cp .env.example .env
# Set EXEMPLAR_ANON_KEY in .env for ingest:  openssl rand -hex 32
docker compose up -d --build
docker compose exec exemplar exemplar bootstrap
export EXEMPLAR_API_KEY=exm_...   # the key bootstrap printed
exemplar datasets list
```

The settings live in `.env`, which git ignores; `.env.example` lists them
with their defaults:

| Setting | Default | Meaning |
|---------|---------|---------|
| `EXEMPLAR_VERSION` | `dev` | Image tag, and the version exemplar reports |
| `EXEMPLAR_BIND` | `127.0.0.1` | Address the API is published on; `0.0.0.0` only behind a TLS proxy |
| `EXEMPLAR_PORT` | `8080` | Port the API is published on |
| `EXEMPLAR_ANON_KEY` | empty | The anonymisation key; empty leaves ingest off |
| `EXEMPLAR_MAX_INGEST_MB` | `200` | Largest upload one ingest or anonymise run accepts |
| `EXEMPLAR_MAX_CONCURRENT_RUNS` | `4` | Most ingest and anonymise runs held at once, together |
| `COMPOSE_PROFILES` | empty | `presidio` also runs Presidio |
| `EXEMPLAR_PRESIDIO_URL` | empty | `http://presidio:3000` makes exemplar use it; empty uses the native detector |
| `EXEMPLAR_DETECTOR` | empty | `combined` runs the native detector with Presidio; empty follows the URL |
| `PRESIDIO_WORKERS` | `4` | Presidio's workers: keep it equal to the runs above (it cannot follow them, as `0` runs means no limit) |
| `PRESIDIO_IMAGE` | `presidio-analyzer:2.2.362` | The version exemplar is tested against; change it only to one you have tested |

To run Presidio, set both `COMPOSE_PROFILES=presidio` and
`EXEMPLAR_PRESIDIO_URL=http://presidio:3000`; one without the other leaves
Presidio idle or exemplar without a detector it can reach. Add
`EXEMPLAR_DETECTOR=combined` to run the native detector with it. Without
`EXEMPLAR_DETECTOR`, Compose passes on an `ANON_DETECTOR` from `.env` or the
shell instead, so a detector chosen under the application's own name is
kept, and a contradictory setting (`native` with a URL, `presidio` without
one) stops the server at start. The URL comes from `EXEMPLAR_PRESIDIO_URL`
only: a plain `PRESIDIO_URL` that another tool on the host exports is not
passed on, as it would send every document's text to that tool's host. Compose always sets these variables, empty or not, and the
environment wins over the config file, so set the detector and URL in
`.env`, not in a mounted `exemplar-config.toml`.
Presidio takes a minute or two to load its model after it starts; until it
is up, anonymising answers "the anonymiser's detector is unavailable; try
again later" and everything else works.
It needs about 1.3 GiB of memory and 768 MiB more for each worker (about
4.3 GiB with 4), and a CPU that exposes AVX: without it,
Presidio's numpy fails to load (`import numpy`, in `_multiarray_umath`),
its worker restarts in a loop, and every file is "detector unavailable". A
virtual machine must pass the host's CPU features through: in Proxmox, set
the VM's CPU type to `host` (`kvm64` and `x86-64-v2-AES` hide them). The
server logs why each detector call failed (`WARN anonymise: the detector
failed error=…`), so a failing Presidio shows in exemplar's log as well as
its own.

`latest` is not used: a new Presidio image can need more of the CPU, or
behave differently, without warning. Moving to a new version is a test
like any other (`task test:presidio` with `PRESIDIO_IMAGE` set).

The key reaches the container as an environment variable, so anyone who can
run `docker inspect` on this machine can read it. On a shared host, use a
key file instead: mount it read-only, owned by UID 10001 with mode 600, and
set `ANON_KEY_FILE` to its path.

**Upgrade:** `git pull && docker compose up -d --build`. Migrations run when
`serve` starts.

**Back up** while it runs, copy the archive out, then remove it from the
volume:

```bash
docker compose exec exemplar exemplar backup --output /app/data/backup.tar.gz
docker compose cp exemplar:/app/data/backup.tar.gz ./backup-$(date +%F).tar.gz
docker compose exec exemplar rm /app/data/backup.tar.gz
```

**Restore** with the server stopped. The archive is streamed in as the
container's user: `docker compose cp` would leave it owned by root, where
`restore` cannot read it.

```bash
docker compose stop exemplar
docker compose run --rm -T --entrypoint sh exemplar -c 'umask 077; cat > /app/data/restore.tar.gz' < backup.tar.gz
docker compose run --rm exemplar restore /app/data/restore.tar.gz --overwrite
docker compose run --rm --entrypoint rm exemplar /app/data/restore.tar.gz
docker compose start exemplar
```

`--overwrite` moves the data it replaces aside in the volume
(`exemplar.db.pre-restore-<time>`, `blobs.pre-restore-<time>`); delete it
with `docker compose exec exemplar rm -r …` once you no longer need it.

See [backup-and-exchange.md](backup-and-exchange.md).

## Nomad

`exemplar.nomad` runs one group: exemplar, with the native detector by
default. With `-var detector=presidio` (or `combined`, which runs the
native detector with it) it adds Presidio as a sidecar that
starts first, sharing a bridge network so exemplar reaches it on
`localhost:3000`. exemplar registers the `exemplar` service with Nomad's
service discovery, with a `/health` check. It takes uploads of up to
100 MiB (`MAX_INGEST_MB`) and holds `runs` of them at once (4 by default).
Memory follows `runs`: 1 GiB per run for exemplar, about 4 GiB with 4
(`-var runs=2` asks for 2 GiB), and the job sets `GOMEMLIMIT` to 90% of
it, so Go's collector works harder near the limit instead of letting
garbage grow to twice what is live. With Presidio, it gets a worker for each
run and 1.25 GiB plus 768 MiB per worker more, about 8.3 GiB together with
4. Raise
`MAX_INGEST_MB` only with exemplar's memory. The job always sets
`ANON_DETECTOR` and `PRESIDIO_URL`, empty or not, and the environment wins
over the config file, so choose the detector with `-var detector=…`, not
in a config file you render or mount.

The cluster needs:

- clients with the Docker driver and the CNI plugins (bridge networking);
- the image where clients can pull it: the job uses the published
  `ghcr.io/martinsuchenak/exemplar:latest` unless `-var image=…` names
  another (pin a version in production);
- a host volume called `exemplar-data`, writable by UID 10001, in the
  client's configuration. It pins the job to that client:

  ```hcl
  client {
    host_volume "exemplar-data" {
      path      = "/opt/exemplar/data"
      read_only = false
    }
  }
  ```

Then:

```bash
# The anonymisation key (optional: without it, ingest stays off)
nomad var put nomad/jobs/exemplar anon_key=$(openssl rand -hex 32)

# A release with the native detector (after 0.6.0); an older image
# ignores the detector variable and will not ingest without Presidio.
nomad job run -var image=ghcr.io/martinsuchenak/exemplar:<version> exemplar.nomad

# The first admin key
nomad alloc exec -task exemplar <alloc-id> exemplar bootstrap
```

The job's variables are `image`, `detector` (`native`, `presidio` or `combined`),
`presidio_image` (pin a tested version),
`runs` (1 to 16) and `datacenters`. The key is read from the Nomad variable
`nomad/jobs/exemplar` (item `anon_key`) into the task's environment; only
this job and holders of a token that can read that variable see it.
Changing the variable restarts the task.

`count` is 1 and must stay 1 (SQLite). An update stops the old allocation
before the new one starts, so two servers never share the database. The
task gets 35 seconds to stop, enough for requests in flight to finish.
Back up with `nomad alloc exec -task exemplar <alloc-id> exemplar backup
--output /app/data/backup.tar.gz`; the archive lands in the host volume.
