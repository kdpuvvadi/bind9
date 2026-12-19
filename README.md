# bind9

A simple, container-friendly setup for running a BIND 9 DNS server using Docker Compose.

## Overview

This project provides a straightforward way to deploy a BIND 9 DNS server using Docker. It leverages best practices for maintainability and portability, mapping local configuration files into the container and exposing required ports for DNS functionality.

## Features

- **Docker Compose integration** for easy setup and management
- **Custom configuration support**: Easily mount your own `named.conf`, zone files, and other config
- **Volume mapping** for persistent and customizable DNS records
- **Support for both TCP and UDP port 53**
- Ideal for homelab, dev, and small production environments

## Directory Structure

```
bind9/
├── compose.yaml
├── config/
│ ├── named.conf
│ └── <other config/zone files>
├── .env.eg
├── .gitignor
├── LICENSE
```

- **compose.yaml**: Main Docker Compose file that defines the service.
- **config/**: Store your BIND configuration and zone files here.
- **.env.eg**: Example environment configuration.

## Getting Started

### Prerequisites

- [Docker](https://www.docker.com/)
- [Docker Compose](https://docs.docker.com/compose/)

### Setup Instructions

1. **Clone This Repository**

```
git clone https://github.com/kdpuvvadi/bind9.git
cd bind9
```

2. **Configure DNS**

Place your BIND config files and zones in the `config/` directory. Files might include:
- `named.conf`
- Zone files (e.g., `db.example.com`)

3. **(Optional) Customize Environment Variables**

Copy `.env.eg` to `.env` and edit as needed for your environment.

4. **Generate reverse zones and enable the pull hook**

Reverse (PTR) zones are not stored in git. `generate_ptr.py` builds `config/db.*.reverse` and `config/named.conf.reverse` from the A records in the forward zones, and a git hook re-runs it after every `git pull`. `named.conf` still includes `named.conf.reverse`, so run the script once before the first start:

```
sudo apt install python3-dnspython
git config core.hooksPath .githooks
./generate_ptr.py
```

5. **Launch the DNS Server**

```
docker compose up -d
```

6. **Check the Service**

Make sure the DNS server is running:

```
docker compose ps
```

Test DNS resolution using `dig` or `nslookup` from another machine, targeting your server's IP.

## Example `compose.yaml`

A typical Compose file for BIND 9 might look like:

```
---
services:
  bind9:
    container_name: dns
    image: ubuntu/bind9:latest
    env_file:
      - .env
    volumes:
      - ./config:/etc/bind:rw
      - ./cache:/var/cache/bind:rw
      - ./records:/var/lib/bind:rw
      - ./logs:/var/log/bind:rw
    user: root
    ports:
      - 53:53/tcp
      - 53:53/udp
    restart: always
```

## Configuration Notes

- **Zone files and configuration**: Place all your custom configuration in the `config/` directory.
- **Persistence**: All config changes are persistent as they are mapped from your host.
- **Security**: Review and restrict access to the DNS server ports as appropriate for your environment.

## Useful Commands

- **View logs:**

```
docker compose logs bind9
```

- **Reload BIND configuration after changes:**

```
docker compose restart bind9
```

## Reverse zones (PTR)

- `config/db.*.reverse` and `config/named.conf.reverse` are gitignored; never edit them by hand. Add or change A records in the forward `*.zone` files instead.
- `named.conf` includes `named.conf.reverse`, so BIND will not start on a fresh checkout until `./generate_ptr.py` has run (the pull hook does this).
- `.githooks/post-merge` (and `post-rewrite` for `git pull --rebase`) runs `generate_ptr.py` after each pull. It never fails the pull; if dnspython is missing it prints a hint and exits.
- To use a different interpreter (e.g. a virtualenv), set `PTR_PYTHON=/path/to/python` in the environment that runs `git pull`.
- After regenerating, the hook validates the config inside the running container (`named-checkconf -z`) and then runs `docker compose restart bind9`. If validation fails, BIND is **not** restarted and keeps serving the previous config; the errors are printed in the `git pull` output. If `bind9` isn't running, it is left alone.
- The user running `git pull` needs access to Docker (e.g. membership in the `docker` group). Set `DNS_RESTART=0` to skip the validation and restart.

## Companion UI

A small read-only web UI lives in `ui/` (Go, single binary, no JavaScript build). It shows:

- **Dashboard**: uptime, BIND version, queries since boot, top query types and response codes, recent queries
- **Zones**: every zone from `named.conf` (including `named.conf.reverse`) with serial, record count and data source
- **Records**: all records of a zone, filterable by name, data and type
- **Query log**: recent queries with client/name/type filters and a live tail

It runs as the `ui` service in `compose.yaml` and listens on port **5380** of the host. A multi-arch image (amd64/arm64) is published to `ghcr.io/kdpuvvadi/bind9-ui` by the `UI Image` workflow on every push to `main` that touches `ui/` (tags: `latest`, `main`, `sha-<commit>`, and `X.Y.Z`/`X.Y` for `vX.Y.Z` git tags):

```
docker compose pull ui && docker compose up -d ui
```

To build locally instead: `docker compose up -d --build ui`.

Then open `http://<server-ip>:5380`.

### Where the data comes from

| Data | Source |
| --- | --- |
| Zone list | `config/named.conf` and its includes, mounted read-only |
| Records | AXFR from `127.0.0.1` (live, includes dynamic updates); falls back to the zone file if the transfer is refused |
| Query log | `logs/queries.log`, mounted read-only |
| Stats | BIND statistics channel at `http://127.0.0.1:8080` |

Notes:

- Live records need `allow-transfer { 127.0.0.1; };` in `named.conf` (already set). Zones are only re-transferred when their serial changes, and the UI's own transfers are hidden from the query log view (filter by type `AXFR` to see them).
- The query log is only written when `USE_CONFIG_FILE_LOGGING=1` is set in `.env`; otherwise the image runs `named -g` and logs to stderr.
- The container runs as uid/gid 1000. If it can't read `logs/queries.log`, set `UI_UID`/`UI_GID` in `.env` to match the file's owner (`ls -ln logs/`).
- The UI has **no authentication**. Keep port 5380 on your LAN/Tailscale only.

### Configuration

All settings are optional environment variables:

| Variable | Default |
| --- | --- |
| `LISTEN_ADDR` | `:5380` |
| `BIND_CONFIG` | `/etc/bind/named.conf` |
| `QUERY_LOG` | `/var/log/bind/queries.log` |
| `DNS_ADDR` | `127.0.0.1:53` |
| `STATS_URL` | `http://127.0.0.1:8080` |

JSON endpoints are available at `/api/zones`, `/api/zones/{name}`, `/api/queries` and `/api/stats`.

### Local development

```
./generate_ptr.py   # named.conf includes the generated reverse zones
cd ui
go test ./...
BIND_CONFIG=../config/named.conf QUERY_LOG=../logs/queries.log go run .
```

## References

- [Official ubuntu/bind9 image](https://hub.docker.com/r/ubuntu/bind9)
- General guides to running BIND 9 with Docker Compose

## License

MIT(/LICENSE)
