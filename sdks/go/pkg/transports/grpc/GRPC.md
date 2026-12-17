# gRPC Transport

`grpc.Transport` exposes Catena handlers through the generated `CatenaService` gRPC API.

## Import
```go
import "github.com/rossvideo/catena/sdks/go/pkg/transports/grpc"
```

## Constructor

```go
grpcTransport := grpc.NewTransport(grpc.DefaultOptions())
// or start from the defaults and customize
opts := grpc.DefaultOptions()
opts.Port = 6254
opts.Reflection = false
grpcTransport := grpc.NewTransport(opts)
```

Register it on the shared server:

```go
srv := catena.NewServer(100)
if err := srv.RegisterTransport(grpcTransport); err != nil {
    panic(err)
}
```

## TLS

The server uses TLS transport credentials when `Options.TLS.Enabled` is true:

```go
opts := grpc.DefaultOptions()
opts.TLS.Enabled = true
opts.TLS.CertFile = "/etc/catena/certs/server.crt" // PEM server certificate
opts.TLS.KeyFile = "/etc/catena/certs/server.key"  // PEM private key
// Optional mutual TLS (client certificate verification):
// opts.TLS.ClientCAFile = "/etc/catena/certs/clients-ca.crt"
// opts.TLS.MutualAuth = true
grpcTransport := grpc.NewTransport(opts)
```

Behavior:

- `CertFile` and `KeyFile` are required when TLS is enabled. Because gRPC credentials must be supplied at server construction, an invalid TLS configuration is recorded by `NewTransport` and returned as an error from `Start` (registration via `RegisterTransport` fails).
- With `MutualAuth`, clients must present a certificate signed by the CA bundle in `ClientCAFile` or the TLS handshake is rejected.
- Minimum accepted protocol version is TLS 1.2.
- Clients must then dial with TLS credentials, e.g. `grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{...}))`; plaintext (insecure) clients will fail to connect.
- Env/CLI configuration: `{PREFIX}_GRPC_TLS_ENABLED`, `{PREFIX}_GRPC_TLS_CERT_FILE`, `{PREFIX}_GRPC_TLS_KEY_FILE`, `{PREFIX}_GRPC_TLS_CLIENT_CA_FILE`, `{PREFIX}_GRPC_TLS_MUTUAL_AUTH` (flags `--grpc-tls-*`).

## Resource Limits and Keepalive

Message size, concurrent-stream, and keepalive settings on `Options` are passed straight through to grpc-go as `grpc.ServerOption`s. The [grpc-go server](https://pkg.go.dev/google.golang.org/grpc) and [keepalive](https://pkg.go.dev/google.golang.org/grpc/keepalive) docs are authoritative for how a value is applied, including zero and the library defaults.

Negative durations are rejected from the environment and flags. `NewTransport` also rejects a `MaxConnectionAge` that is negative or from 1ns through 9ns, including a value set in code: grpc-go's connection-age jitter panics on those values, and that panic kills the process when a client connects. Zero is allowed. `NewTransport` records that failure and `Start` returns it.

```go
opts := grpc.DefaultOptions()
opts.MaxRecvMsgSize = 8 << 20             // accept requests up to 8 MiB
opts.MaxConcurrentStreams = 100           // in-flight RPCs allowed on one connection
opts.MaxConnectionIdle = 30 * time.Minute // reap unused connections after 30m
grpcTransport := grpc.NewTransport(opts)
```

Options:

- `MaxRecvMsgSize` (default 4 MiB): largest message the server accepts.
- `MaxSendMsgSize` (default 4 MiB): largest message the server sends.
- `MaxConcurrentStreams` (default 100): in-flight RPCs allowed on one client connection.
- `MaxConnectionIdle` (default 15m): closes connections that have had no active RPCs for this long.
- `MaxConnectionAge` (default 0): longest a connection may stay open.
- `MaxConnectionAgeGrace` (default 0): how long RPCs already open may continue after `MaxConnectionAge`.
- `KeepaliveTime` (default 2h): how long a connection may be quiet before the server pings the client.
- `KeepaliveTimeout` (default 20s): how long the server waits for a ping ack before closing the connection.
- `KeepaliveMinTime` (default 5m): minimum interval allowed between client keepalive pings.
- `PermitWithoutStream` (default false): allow client keepalive pings on connections with no active RPCs.

Behaviour:

- Always start from `grpc.DefaultOptions()` (or `config.InitOptions`) and change individual fields. The values are passed through unchanged.
- `MaxSendMsgSize` limits each message, not each stream. Handlers that stream large assets through `ExternalObjectRequest`, or large device models through `DeviceRequest`, must split them into chunks that each fit within the limit. An oversized chunk fails the RPC with `ResourceExhausted`.
- `MaxConnectionAge` and `MaxConnectionAgeGrace` default to 0 so long-lived `Connect` streams and in-progress `ExternalObjectRequest` transfers are not cut off.

Env/CLI configuration: `{PREFIX}_GRPC_MAX_RECV_MSG_SIZE`, `{PREFIX}_GRPC_MAX_SEND_MSG_SIZE`, `{PREFIX}_GRPC_MAX_CONCURRENT_STREAMS`, `{PREFIX}_GRPC_MAX_CONNECTION_IDLE`, `{PREFIX}_GRPC_MAX_CONNECTION_AGE`, `{PREFIX}_GRPC_MAX_CONNECTION_AGE_GRACE`, `{PREFIX}_GRPC_KEEPALIVE_TIME`, `{PREFIX}_GRPC_KEEPALIVE_TIMEOUT`, `{PREFIX}_GRPC_KEEPALIVE_MIN_TIME`, `{PREFIX}_GRPC_KEEPALIVE_PERMIT_WITHOUT_STREAM` (flags `--grpc-max-*` / `--grpc-keepalive-*`).

## Implemented RPCs

Implemented against shared runtime handlers:

- `GetPopulatedSlots`
- `DeviceRequest` (server-streaming response)
- `GetValue`
- `GetParam` (forwarded to GetComponent with kind PARAM)
- `GetComponent`
- `SetValue`
- `MultiSetValue`
- `ExternalObjectRequest` (server-streaming response)
- `ExecuteCommand` (server-streaming response)
- `ParamInfoRequest` (server-streaming response)
- `Connect`
- `AddLanguage`
- `LanguagePackRequest`
- `ListLanguages`
- `RefreshToken`

Currently unimplemented (returns `Unimplemented`):

- `UpdateSubscriptions`
- `RevokeAccess`

## Handler Mapping

RPC methods invoke the same handlers registered on `catena.Server`:

- `DeviceRequest` -> `RegisterGetDeviceHandler`
- `GetValue` -> `RegisterGetValueHandler`
- `GetParam` -> `RegisterGetComponentHandler` (invoked with kind PARAM; the response is unwrapped to the param)
- `GetComponent` -> `RegisterGetComponentHandler`
- `SetValue` / `MultiSetValue` -> `RegisterSetValueHandler` (the handler receives `[]SetValueEntry`; `SetValue` delivers a one-element slice, `MultiSetValue` delivers the full slice for atomic application)
- `ExternalObjectRequest` -> `RegisterReadAssetHandler`
- `ExecuteCommand` -> `RegisterExecuteCommandHandler`
- `ParamInfoRequest` -> `RegisterParamInfoHandler`

## Streaming Responses (`DeviceRequest`, `ExternalObjectRequest`, `ParamInfoRequest`, `ExecuteCommand`)

`DeviceRequest`, `ExternalObjectRequest`, `ParamInfoRequest`, and
`ExecuteCommand` are server-streaming RPCs. The registered handler receives a
`catena.Stream[T]` (or, for `DeviceRequest`, a `catena.DeviceStream`) and
sends each response through it; every chunk is sent over the gRPC stream as
its wire proto (`DeviceComponent` / `ExternalObjectPayload` /
`ParamInfoResponse` / `CommandResponse`).

- A stream that produces no chunks completes as an empty successful stream
  (EOF), not an error.
- A terminal error is returned as the RPC status via `ToGRPCCode`; any chunks
  already sent remain on the stream.
- `DeviceRequest`: the handler sends the device first, exactly once, with
  `stream.SendDevice`; a small device model is typically sent whole that way.
  A large one may be sent as a device skeleton followed by param /
  shared-constraint / menu / command / language-pack components sent with
  `stream.Send` (`st2138.ParamComponent`, `st2138.ConstraintComponent`,
  `st2138.MenuComponent`, `st2138.CommandComponent`, `st2138.LanguagePackComponent`).
  Clients merge the components back into one device model.
- `ExternalObjectRequest`: a large asset may be broken into several
  `ExternalObjectPayload` chunks; the client concatenates the embedded
  payload bytes in send order (metadata, digest, and cachable come from the
  first chunk).
- `ExecuteCommand` reads `req.Respond` (a proto bool, defaulting to `false`) to
  gate responses. When `Respond` is `false` the stream completes with no
  `CommandResponse` messages; a client must set `Respond=true` to receive them.

## Streaming Updates (`Connect`)

`Connect` registers a transport-owned connection and streams `PushUpdates` generated by:

```go
srv.BroadcastUpdate(slot, "volume", 42)
```

Every active push stream across transports receives the update through shared server connection management.

Connection lifecycle details:

- When a client calls `Connect`, the transport registers with `RegisterTransportConnection(owner)`.
- The returned `connection.Updates` channel is the source of push updates to forward on the gRPC stream.
- The transport ends the stream when `connection.Done` is closed, and calls `DeregisterConnection(connID)` when it does. `Done` closes for server shutdown and for token expiry.
- On token expiry the RPC finishes with `UNAUTHENTICATED` `/ "Token expired"`.
- A token whose effective expiry (`exp` plus the validator leeway) has already passed is rejected. With authorization disabled, Connect has no token expiry.
- A client keeps a stream open past its token's expiry by calling `RefreshToken` with a new token before the old one expires. The stream itself is never reopened.
- With authorization enabled, `Connect` records the connection's identity from the registering token (the `sid` claim, or else `sub` and `azp`/`client_id`). A token that carries neither is rejected.

## Refreshing a Token (`RefreshToken`)

An access token may live for minutes but a `Connect` stream does not. A client calls `RefreshToken` with a new token to extend its live streams without reconnecting.

- The new token goes in the `authorization` metadata, like on every other RPC. It is validated the same way, and a missing or invalid token fails with `UNAUTHENTICATED`. The caller needs at least one read scope, otherwise the call fails with `PERMISSION_DENIED`. Nothing about the previous token is sent.
- The request carries an optional human-readable `reason`. The server logs it, together with how many connections matched, but never logs the token or its claims.
- The server finds the connections to extend from the new token alone: the `sid` claim if present, otherwise `sub` plus the client id (`azp`, or `client_id` where `azp` is absent).
- Every live connection with that identity has its expiry moved to the new token's expiry (`exp` plus the validator leeway), even if that is earlier than before, and its scopes are replaced by the new token's, whether they narrow or widen. Connections of any other identity are untouched. Closing and already-expired connections are never extended.
- `connected: false` means the refresh matched no live connection, so no stream was extended. Any streams the client still holds stay open until their current expiry and then close. The client should open a new stream with the new token before that. It is a successful response, not an error.
- `connected: true` and `exp: 0` means the connection has no expiry. Stop refreshing. That is what authorization-disabled servers always return, and they do it without validating a token. Returning `connected: false` there would make a compliant client reconnect forever.
- The `exp` in the response is the new token's raw `exp` claim. The time the server actually stores is that claim plus the validator leeway.

Why owner is required:

- Connections are associated with the transport instance that created them.
- This enables targeted cleanup through `ShutdownTransportConnections(owner)`.
- A single transport can deregister/shutdown and clean up only its own connections without terminating streams owned by other transports.

## Error Mapping

Catena status codes are translated with `ToGRPCCode`.

Examples:

- `OK` -> `codes.OK`
- `NOT_FOUND` -> `codes.NotFound`
- `INVALID_ARGUMENT` -> `codes.InvalidArgument`
- `UNIMPLEMENTED` -> `codes.Unimplemented`
- `UNAVAILABLE` -> `codes.Unavailable`

In production mode, detailed error text is sanitized to status code names.

## Reflection

Reflection can be enabled at construction time:

```go
opts := grpc.DefaultOptions()
opts.Reflection = true
grpcTransport := grpc.NewTransport(opts)
```

When enabled, tools such as `grpcurl` can discover services and methods dynamically.

## Health Service

The standard `grpc.health.v1` health service is registered by default, so tools such as `grpc_health_probe`, Kubernetes native gRPC probes and the Go SDK's `cmd/catena-healthcheck` can check the server. It reports `SERVING` while running and switches to `NOT_SERVING` when `Shutdown` begins.

It can be turned off with `PREFIX_GRPC_DISABLE_HEALTH=true` / `--grpc-disable-health`, or in code:

```go
opts := grpc.DefaultOptions()
opts.DisableHealth = true
grpcTransport := grpc.NewTransport(opts)
```

## Graceful Shutdown

`grpc.Transport.Shutdown(ctx)` performs graceful stop first, then forces stop if context expires.

Because `grpc.Server.GracefulStop()` waits for active streams to finish, gRPC shutdown should also request owner-scoped runtime stream signaling:

- gRPC starts graceful stop so no new RPCs are accepted.
- gRPC requests `ShutdownTransportConnections(ctx, owner)` so active `Connect` streams receive `connection.Done` and exit.
- gRPC waits for graceful completion and falls back to forced stop on context timeout.
- Server-level shutdown still provides a final force-drain safety net.

Context contract:

- `Start(ctx, runtime)` accepts `ctx` for future-proof transport lifetime control, even when current startup paths do not fully depend on it.
- `Shutdown(ctx)` must respect `ctx` as a deadline/cancel signal and MUST return by that deadline.

Caller guidance:

- Prefer `context.WithTimeout` when calling shutdown (`srv.Shutdown(ctx)` or `srv.DeregisterTransport(ctx, grpcTransport)`).
- gRPC graceful shutdown can hang without a deadline; always providing one makes shutdown behavior predictable.

At the server level:

```go
srv.Shutdown(ctx)
srv.Wait()
```

To remove only gRPC transport:

```go
_ = srv.DeregisterTransport(ctx, grpcTransport)
```
