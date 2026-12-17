# mcp-auth-proxy

A small loopback reverse proxy, run as a sidecar, that injects a **rotating
Kubernetes projected ServiceAccount token** as `Authorization: Bearer <token>`
on every request forwarded to an upstream
[MCP](https://modelcontextprotocol.io/) server.

It is shared by:

| Consumer | Role |
|---|---|
| [openstack-operator](https://github.com/openstack-k8s-operators/openstack-operator) | Adds one proxy sidecar per `OpenStackAssistant` `spec.mcpServers[]` entry that sets `audience` |
| [gitops-mcp](https://github.com/openstack-k8s-operators/gitops-mcp) | Upstream server; validates the token with TokenReview |
| lightspeed-mcps (OpenStackClient MCP sidecar) | Upstream server; validates the token with TokenReview |

## Why a sidecar

- MCP clients such as goose resolve `streamable_http` header values **once**
  at startup. Kubelet rotates projected tokens before they expire, so a static
  bearer header goes stale and starts failing.
- The proxy re-reads the token file on every request (with a short,
  rotation-aware cache). The token and any mTLS client key are never mounted
  into the agent container.
- It is generic. It knows nothing about any particular MCP server.

## Request flow

```
MCP client (agent container)
  │  plain HTTP, loopback only           http://127.0.0.1:<port>/mcp
  ▼
mcp-auth-proxy (sidecar, same pod)
  │  strips any client-supplied Authorization header
  │  reads --token-file  → Authorization: Bearer <projected SA token>
  │  HTTPS (verifies --ca-file, optional mTLS client cert)
  ▼
Upstream MCP server
     TokenReview(token, audiences=[<audience>]) → subject → allow-list
```

## Contract with upstream servers

What an upstream server can rely on:

| Item | Value |
|---|---|
| Credential header | `Authorization: Bearer <JWT>`. Any client-supplied `Authorization` is removed first. |
| Token | Kubernetes projected ServiceAccount token, bound to the pod and audience-scoped. The audience is whatever the pod's `serviceAccountToken.audience` says. |
| Subject | `system:serviceaccount:<namespace>:<serviceaccount>` of the **client** pod (for OpenStackAssistant: `openstackassistant-<name>`) |
| Token lifetime | Set by the pod spec. openstack-operator uses `expirationSeconds: 600`, and kubelet rotates the token at about 80% of its lifetime. |
| `Host` header | The upstream URL's host, so DNS-rebinding `allowed_hosts` checks keep working. |
| Path | Loopback `/mcp` (or `/`) maps to the upstream URL path exactly, so `https://h/openstack/` gets `/openstack/`, not `/openstack/mcp`. `/mcp/<rest>` maps to `<upstream path>/<rest>`. Any other path is forwarded unchanged relative to the upstream host root (e.g. `/checkout/…`, `/.well-known/…`). |
| Query | The upstream URL's query, then the request's query, joined with `&`. |
| Streaming | Responses are flushed immediately (SSE / Streamable HTTP). No write timeout. |

What the proxy expects from the server:

- Validate the bearer token with `authentication.k8s.io/v1` **TokenReview**,
  passing `spec.audiences=[<audience>]`. Accept only when `authenticated` is
  true and the returned `audiences` includes the configured audience.
- Authorize the returned username against an allow-list (or a
  SubjectAccessReview).
- Return `401` for missing or invalid tokens and `403` for subjects that are
  not allowed. The proxy passes these through unchanged.

## Failure behaviour (fail closed)

| Condition | Result |
|---|---|
| `--listen` is not a loopback address | Refuses to start |
| Upstream is not `https` (and `--allow-insecure-upstream` is unset) | Refuses to start |
| Upstream URL contains credentials | Refuses to start |
| Token file is missing, empty, a directory, or contains newlines | `503`, upstream not contacted |
| Upstream TLS verification or mTLS handshake fails | `502` |
| Upstream response-header timeout | `504` |
| CA, client cert or key fails to reload | Previous good TLS config kept, logged |

## Usage

```
mcp-auth-proxy [flags]
mcp-auth-proxy healthcheck [--addr=127.0.0.1:9100] [--timeout=3s]
mcp-auth-proxy version
```

| Flag | Env | Default | Description |
|---|---|---|---|
| `--listen` | `MCP_PROXY_LISTEN` | `127.0.0.1:9100` | Loopback listen address. Non-loopback addresses are refused. |
| `--upstream` | `MCP_PROXY_UPSTREAM` | *(required)* | Upstream MCP endpoint URL |
| `--token-file` | `MCP_PROXY_TOKEN_FILE` | *(required)* | Projected SA token path |
| `--ca-file` | `MCP_PROXY_CA_FILE` | system trust | PEM CA bundle for the upstream (hot-reloaded) |
| `--client-cert` / `--client-key` | `MCP_PROXY_CLIENT_CERT` / `MCP_PROXY_CLIENT_KEY` | | Optional mTLS keypair (hot-reloaded). Set both or neither. |
| `--token-cache-ttl` | `MCP_PROXY_TOKEN_CACHE_TTL` | `5s` | Maximum reuse of a token read from disk. A file swap or change is detected immediately regardless. |
| `--upstream-timeout` | `MCP_PROXY_UPSTREAM_TIMEOUT` | `5m` | Upstream response-header timeout |
| `--allow-insecure-upstream` | `MCP_PROXY_ALLOW_INSECURE_UPSTREAM` | `false` | Permit an `http://` upstream. **The token is sent unencrypted.** This exists for servers that have no TLS endpoint (e.g. the OpenStackClient MCP sidecar when no MCP cert is provisioned). Only use it where the network path is otherwise restricted, e.g. by NetworkPolicy. It cannot be combined with the CA or mTLS flags. |

`GET /healthz` on the loopback listener returns `200` when the upstream TLS
config is loaded and the token file is readable, otherwise `503`. The
`healthcheck` subcommand wraps it for exec probes; the image has no shell or
curl.

See [`deploy/examples/sidecar-pod.yaml`](deploy/examples/sidecar-pod.yaml) for
a complete sidecar spec, including the hardened `securityContext`.

## Library use

`pkg/authproxy` exposes `Config`, `NewProxy` (an `http.Handler`) and
`CheckHealth`, so servers can run end-to-end tests through the real proxy:

```go
p, err := authproxy.NewProxy(authproxy.Config{
    ListenAddr:  "127.0.0.1:9100",
    UpstreamURL: srv.URL + "/mcp",
    TokenFile:   tokenPath,
    CAFile:      caPath,
})
ts := httptest.NewServer(p)
```

The module uses only the Go standard library.

## Build

```
make all            # fmt-check, vet, test (race), build → bin/mcp-auth-proxy
make image          # podman build (CONTAINER_TOOL=docker to override)
make vulncheck      # govulncheck
```

The image is UBI10 minimal, runs as UID 65532, and is built with
`strictfipsruntime`. Its entrypoint is `/mcp-auth-proxy`. CI publishes to
`quay.io/openstack-k8s-operators/mcp-auth-proxy` as `:<sha>`, `:main` and
`:<tag>`, for amd64 and arm64. Consumers should pin by digest.

## License

Apache-2.0
