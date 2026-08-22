# tunnelo

`tunnelo` exposes a local HTTP service or a directory of static files to the
internet via an outbound WebSocket connection. It is a self-hosted MVP similar
in purpose to ngrok: the local machine does not need a public IP address nor
inbound open ports.

The project consists of two programs:

- `tunnelo` — a central server with a public domain;
- `tunnelo-cli` — a local utility that connects a port or directory to that
  server.

At the current stage, only HTTP(S) is supported. Tunneling arbitrary TCP
connections and streaming large bodies will be separate milestones.

## How it works

```text
Browser
  │ GET https://demo.example.com/api/health
  ▼
tunnelo
  │ extracts "demo" from the Host header
  │ finds an active WebSocket tunnel
  ▼
WebSocket tunnel (the client initiated the outbound connection itself)
  ▼
tunnelo-cli on the local machine
  │ proxies the request to 127.0.0.1:<port>
  │ or reads a file from the published directory
  ▼
Local service / files
```

1. The administrator runs `tunnelo` and binds a wildcard DNS
   `*.example.com` to its IP address.
2. For each client token, the server defines the allowed subdomains.
3. The user runs `tunnelo-cli` with a token and one of those subdomains.
4. `tunnelo-cli` establishes an outbound WebSocket connection to `/tunnel`.
5. A public request to `demo.example.com` is transformed into a `TunnelRequest`,
   sent over WebSocket to the local client, and returned as a
   `TunnelResponse`.

An outbound connection generally passes through NAT and corporate firewall rules
more easily than an inbound connection to the local machine.

## Quick start

### 1. Build the binaries

```bash
go build -o tunnelo ./cmd/tunnelo
go build -o tunnelo-cli ./cmd/tunnelo-cli
```

For development you can also use `go run ./cmd/tunnelo` and
`go run ./cmd/tunnelo-cli`.

### 2. Create a token

The token must be a URL‑safe Base64 encoding of 32 random bytes. For example,
in a POSIX shell:

```bash
export TUNNELO_TOKEN="$(head -c 32 /dev/urandom | base64 | tr '+/' '-_' | tr -d '=\n')"
```

Do not leak the token into logs, shell history, or public configurations.

### 3. Set up DNS and TLS

For the domain `example.com`, you need a wildcard DNS record:

```text
*.example.com  A  <public IP of tunnelo>
```

In production, use TLS. The certificate must cover `*.example.com`.
Usually this is a wildcard certificate issued through an ACME DNS‑01 challenge.

### 4. Start the central server

```bash
tunnelo \
  --listen :443 \
  --domain example.com \
  --tls-cert /etc/letsencrypt/live/example.com/fullchain.pem \
  --tls-key /etc/letsencrypt/live/example.com/privkey.pem \
  --credential "$TUNNELO_TOKEN:demo,docs"
```

This command grants the token owner the right to expose only
`demo.example.com` and `docs.example.com`.

For local debugging, TLS is optional:

```bash
tunnelo \
  --listen 127.0.0.1:8080 \
  --domain example.test \
  --credential "$TUNNELO_TOKEN:demo"
```

### 5. Expose a local HTTP service

If your application runs on `localhost:3000`:

```bash
tunnelo-cli \
  --server wss://example.com/tunnel \
  --token "$TUNNELO_TOKEN" \
  --subdomain demo \
  port 3000
```

The utility will print the publication origin, the expected URL, and connection
status. Once connected, the site will be available at `https://demo.example.com`.

For a local server without TLS:

```bash
tunnelo-cli \
  --server ws://127.0.0.1:8080/tunnel \
  --token "$TUNNELO_TOKEN" \
  --subdomain demo \
  port 3000
```

### 6. Publish static files

```bash
tunnelo-cli \
  --server wss://example.com/tunnel \
  --token "$TUNNELO_TOKEN" \
  --subdomain docs \
  files ./public
```

The file mode uses the standard Go file server and adds:

```text
Access-Control-Allow-Origin: *
Access-Control-Allow-Methods: GET, HEAD, OPTIONS
```

## Commands and flags

### `tunnelo-cli`

```text
tunnelo-cli [flags] port <port>
tunnelo-cli [flags] files <directory>
```

| Flag | Description |
| --- | --- |
| `--server` | Required WebSocket server URL: `ws://` or `wss://`. |
| `--token` | Client token. If not set, taken from `TUNNELO_TOKEN`. |
| `--subdomain` | Required reserved subdomain. |
| `--public-domain` | Public base domain for the displayed URL; by default taken from the hostname in `--server`. |

Flags must appear before the `port` or `files` subcommand, as shown in the
examples.

### `tunnelo`

```text
tunnelo --domain <domain> --credential <token:subdomains> [flags]
```

| Flag | Default | Description |
| --- | --- | --- |
| `--listen` | `:8080` | Public HTTP(S) entry and WebSocket endpoint address. |
| `--domain` | — | Required base domain, e.g. `example.com`. |
| `--tunnel-path` | `/tunnel` | WebSocket endpoint path. |
| `--credential` | — | Required repeatable binding `TOKEN:sub1,sub2`. |
| `--tls-cert`, `--tls-key` | — | Paths to PEM certificate and key. Must be set together. |
| `--tls-client-ca` | — | PEM CA to enable mandatory client TLS certificate verification (mTLS). |
| `--max-concurrent-requests` | `100` | Maximum number of concurrently proxied public requests. |
| `--tunnel-rate-limit` | `60` | Tunnel opening attempts per minute per IP. |
| `--public-rate-limit` | `600` | Public HTTP requests per minute per IP. |

`--credential` can be specified multiple times for different users:

```bash
tunnelo \
  --domain example.com \
  --credential "$ALICE_TOKEN:alice" \
  --credential "$BOB_TOKEN:bob,docs"
```

## Tunnel protocol

In the MVP, one WebSocket carries multiple concurrent HTTP requests. Messages
are encoded in JSON. Bodies are of type `[]byte`, so they are transmitted in
Base64 inside JSON.

Server‑to‑client request:

```json
{
  "type": "request",
  "id": "correlation-id",
  "method": "GET",
  "path": "/api/health?full=true",
  "headers": {"Accept": ["application/json"]},
  "body": ""
}
```

Client‑to‑server response:

```json
{
  "type": "response",
  "id": "correlation-id",
  "status": 200,
  "headers": {"Content-Type": ["application/json"]},
  "body": "eyJvayI6dHJ1ZX0="
}
```

There are also `ping`, `pong`, `close`, `log`, and `heartbeat` events. For
liveness, both sides use protocol `ping`/`pong` as well as native WebSocket
ping/pong. After a disconnection, `tunnelo-cli` reconnects with exponential
backoff and jitter.

## HTTP behaviour and limitations

- Each JSON request or response is limited to **1 MiB**. This protects memory,
  but is not suitable for large uploads/downloads yet.
- `tunnelo-cli` does not follow HTTP redirects from the local service itself; it
  returns the redirect to the public client.
- Hop‑by‑hop headers, including `Connection`, `Transfer-Encoding`, and
  `Upgrade`, are stripped from HTTP messages.
- The server removes `Forwarded` and `X-Forwarded-*` headers coming from the
  external client, then sets its own `X-Forwarded-For`, `X-Forwarded-Host`, and
  `X-Forwarded-Proto` before forwarding to the local service.
- If the subdomain is valid but no tunnel is connected, the server returns `502`.
- If the tunnel response times out, the server returns `504`.
- If the concurrent limit is exceeded, `503` is returned; rate limit returns `429`.

## Security

- Tokens contain 256 bits of randomness and are stored in the server registry
  memory as SHA‑256 hashes.
- A token does not grant access to all names; it is tied to an explicit
  whitelist of subdomains.
- In production, use `wss://` and protect TLS keys with file system permissions.
- Restrict access to the `tunnelo` port with firewall rules if needed.
- `--tls-client-ca` enables mTLS. When used, the WebSocket client must present
  a certificate signed by the specified CA; the current CLI does not yet have
  flags for a client certificate, so this mode requires a client with appropriate
  TLS configuration.
- Do not expose admin interfaces, databases, or services without built‑in
  authentication just because they are now reachable from the internet.

## Development and testing

```bash
make fmt
make build
make test

go vet ./...
go test -race ./...
```

Tests cover protocol, tokens, client, server, CLI, reconnect, CORS, public rate
limiting, and a full HTTP round‑trip through a local WebSocket tunnel.

## Current MVP limitations

- Dynamic assignment of a random subdomain by the server is not yet implemented:
  the name must be pre‑added to `--credential` and passed as `--subdomain`.
- No raw TCP tunnels: only HTTP(S) is supported.
- No binary streaming protocol; bodies larger than 1 MiB are rejected.
- The token registry is stored in memory and set via flags at server startup;
  no users, database, admin UI, or token rotation.
- TLS certificates and wildcard DNS are configured outside the application.

## Project structure

```text
cmd/
  tunnelo-cli/        # local CLI
  tunnelo/            # central server
internal/
  auth/               # tokens and subdomain whitelist
  client/             # WebSocket client and local relay
  protocol/           # JSON tunnel contract
  server/             # tunnel manager, HTTP proxy, rate limits
  e2e/                # end‑to‑end tests
  util/               # configuration, IDs, signals
ROADMAP.md            # implementation milestones
```
