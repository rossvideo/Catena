# Catena Go Transports

This package contains transport implementations for the Catena Go SDK.

The server architecture is now transport-agnostic:

- Create one `catena.Server`
- Register your slot handlers once
- Attach one or more transports from this package (REST, gRPC)

## Package Overview

- `rest.Transport`: HTTP/REST transport (`st2138-api` routes, SSE streaming)
- `grpc.Transport`: gRPC transport (`CatenaService`, server-streaming endpoints)
- Shared status and JSON helpers used by the REST layer

## Quick Start

`transports.RegisterFrom` is the recommended setup path for simple implementations. It reads `UseGrpc` and `UseRest` on a `RuntimeOptions` value and registers `grpc.NewTransport(opts.Grpc)` and `rest.NewTransport(opts.Rest)` for each enabled transport. When both are enabled, gRPC is registered first. If neither toggle is set, it returns `ErrNoTransportEnabled`. If registration fails, the error names the transport (`register gRPC transport` or `register REST transport`) and wraps the error from `RegisterTransport`. A transport that already started is left registered.

If dynamic transports or explicit deregistering is required, then transports should be manually registered individually as `transports.RegisterFrom` does not return the transport references.

Set any REST fallback on `opts.Rest` before calling `RegisterFrom`. The helper passes that options struct through, so the fallback does not need a transport reference after construction.

To attach one transport yourself, construct it with `grpc.NewTransport` or `rest.NewTransport` and pass it to `srv.RegisterTransport`.

```go
package main

import (
    "context"
    "log/slog"
    "net/http"
    "os"
    "os/signal"
    "syscall"

    "github.com/rossvideo/catena/sdks/go/pkg/catena"
    "github.com/rossvideo/catena/sdks/go/pkg/st2138"
    "github.com/rossvideo/catena/sdks/go/pkg/transports"
)

func main() {
    opts := catena.DefaultRuntimeOptions()
    opts.UseGrpc = true
    opts.UseRest = true
    // Optional: without a logger the SDK and its transports stay silent.
    opts.Server.Logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
    srv, err := catena.NewServer(opts.Server)
    if err != nil {
        panic(err)
    }

    // The SDK manages the mandatory product struct; register it once per slot.
    srv.RegisterProductStruct(0, catena.ProductStruct{
        Name:         "My Device",
        Vendor:       "Ross Video",
        Version:      "1.0.0",
        SerialNumber: "SN-0001",
    })

    // Register handlers once. All registered transports share this runtime.
    // catena.DeviceComponentsForRequest chunks a whole device into a skeleton
    // plus component sends; a small model could equally be sent whole with a
    // single stream.SendDevice call. req also carries the client's
    // Language, DetailLevel and SubscribedOids (never set over REST) so the
    // handler can tailor the model.
    srv.RegisterGetDeviceHandler(0, func(ctx catena.HandlerContext, req catena.GetDeviceRequest, stream catena.DeviceStream) catena.StatusResult {
        device, err := st2138.NewDevice(req.Slot).Build()
        if err != nil {
            return catena.StatusError(err)
        }
        return catena.DeviceComponentsForRequest(&device, stream)
    })

    // Optional custom HTTP routes that match no ST 2138 route.
    // Set on RestOptions before RegisterFrom; the helper passes them through.
    opts.Rest.Fallback = func(w http.ResponseWriter, r *http.Request) {
        http.Error(w, "endpoint not found", http.StatusNotFound)
    }
    if err := transports.RegisterFrom(srv, opts); err != nil {
        panic(err)
    }

    ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
    defer stop()

    <-ctx.Done()
    srv.Shutdown(context.Background())
    srv.Wait()
}
```

## Transport Lifecycle

`catena.Server` owns transport lifecycle:

- `RegisterTransport(transport)` starts the transport
- `DeregisterTransport(ctx, transport)` removes and shuts down one transport
- `Shutdown(ctx)` shuts down all registered transports and active push connections
- `Wait()` blocks until server shutdown completes

## Shared Handler Surface

Both transports invoke the same registered handlers from `catena.ServerRuntime`:

- `RegisterGetDeviceHandler`
- `RegisterGetValueHandler`
- `RegisterSetValueHandler` (handles both single and multi set requests; single endpoints deliver a one-element `[]SetValueEntry`, multi endpoints deliver the full slice)
- `RegisterReadAssetHandler` (REST GET, gRPC ExternalObjectRequest)
- `RegisterCreateAssetHandler` (REST POST / CreateAsset)
- `RegisterUpdateAssetHandler` (REST PUT / UpdateAsset)
- `RegisterDeleteAssetHandler` (REST DELETE / DeleteAsset)
- `RegisterExecuteCommandHandler`
- `RegisterParamInfoHandler`
- `RegisterHeartbeatHandler`

The mandatory product struct is managed by the SDK, not by a handler: call `RegisterProductStruct(slot, catena.ProductStruct{...})` and the SDK will inject it into GetDevice and serve product/* on GetValue and ParamInfo (rejecting writes by default). This means common product handling doesn't need any separate handler fallback. If desired, business logic can still implement its own handler for custom or fallback behavior, but the SDK manages all standard product struct handling and fallback messaging automatically. The product param carries the `st2138:mon` access scope: when authorization is enabled, callers without the monitor read scope do not receive the product param on GetDevice and are denied product/* requests on GetValue, GetParam, and ParamInfo.

Use `BroadcastUpdate(slot, fqoid, value)` to fan out push updates to all active REST and gRPC stream clients.

## Connect Connection Model

Streaming endpoints (`GET /st2138-api/v1/connect` and gRPC `Connect`) use shared runtime-managed connections.

Transport behavior:

- The transport calls `ServerRuntime.RegisterTransportConnection(owner)` when a client subscribes.
- The runtime returns `(connID, connection)`.
- If the connection is not accepted (for example, too many active connections), `connID` is negative and the transport should reject the subscription.
- The transport reads `connection.Updates` and propagates each update over its protocol stream (SSE or gRPC).
- The transport must end the stream when `connection.Done` is closed, for any reason: server shutdown, owner cleanup, or token expiry. It calls `DeregisterConnection(connID)` when the stream ends.
- The transport may read `connection.CloseReason()` after `Done` is closed to choose the status it returns. `CloseReasonExpired` is token expiry. `CloseReasonShutdown` is server or transport shutdown. A transport that does not read the reason still ends the stream on `Done`.
- With authorization enabled, the queue closes the connection when the token's effective expiry passes. That expiry starts as the registering token's `exp` plus the JWT validator's leeway. A successful RefreshToken moves it to the new token's `exp` plus the same leeway. The transport does not read the token again.
- A token whose effective expiry has already passed at registration is rejected with Unauthenticated (`"Token expired"`), and the stream is not opened. gRPC and REST map that status as described in their own docs. A token still inside the leeway window has a future effective expiry, so registration succeeds and the connection stays open until that time.
- With authorization disabled, the connection has no expiry and is never closed for token expiry.
- A client extends its live streams by calling RefreshToken (gRPC) or `GET /st2138-api/v1/access` (REST) with a new token. The server matches connections from that token alone: the `sid` claim if present, otherwise `sub` plus the client id (`azp`, or `client_id` where `azp` is absent).
- `connected: false` means the refresh matched no live connection, so no stream was extended. Any streams the client still holds stay open until their current expiry and then close. The client should open a new stream with the new token before that. It is a successful response, not an error.
- `connected: true` and `exp: 0` means the connection has no expiry. Stop refreshing. That is what authorization-disabled servers always return, and they do it without validating a token.
- The `exp` in the response is the new token's raw `exp` claim. The time the server actually stores is that claim plus the validator leeway.

Why `owner` is required:

- Each connection is associated with the transport instance that registered it.
- During deregistration/shutdown of a single transport, the transport can optionally request runtime cleanup via `ShutdownTransportConnections(ctx, owner)` to close only that transport's active connections.
- This prevents one transport from accidentally disrupting another transport's client streams and ensures targeted cleanup.

Shutdown model across transports:

- Transports handle protocol-specific graceful drain in their own `Shutdown(ctx)` implementation.
- Requesting owner-scoped cleanup through `ShutdownTransportConnections(ctx, owner)` is optional in the API contract, but is often important in practice for transports with long-lived streams.
- gRPC and REST both use this owner-scoped runtime drain to help active stream handlers exit promptly during graceful shutdown.
- A transport that truly has no runtime-managed streams may skip the request.
- The parent server still performs final shutdown cleanup as a safety net if a transport does not finish cleanup by itself.

## Transport Context Contract

The `catena.Transport` interface requires contexts for both lifecycle functions:

- `Start(ctx, runtime)`:
    - `ctx` is included for forward compatibility and graceful lifetime coordination.
    - Even if a transport does not fully consume the context today, the API shape avoids future breaking refactors when a transport needs context-aware startup/cleanup behavior.
    - `Start` should return quickly after launching background serving work.
- `Shutdown(ctx)`:
    - `ctx` is the shutdown deadline/cancellation boundary.
    - Transport implementations MUST respect `ctx` and return by the context deadline/cancellation.
    - Graceful drain is preferred, but implementations must not block indefinitely.
    - Implementations may optionally request runtime-owned stream signaling; for transports with long-lived runtime-managed streams this is typically part of graceful completion.

Caller guidance:

- Callers are strongly encouraged to pass a timeout-bounded context (for example, `context.WithTimeout`) to `Shutdown`.

## Request Timing

Handlers can measure how long a request spent in transit without touching raw `Metadata`. Both requestStart and requestReceived are set by the server when it builds the `HandlerContext`, so they behave the same for every transport whether authorization is enabled or disabled:

- `ctx.RequestStart() (start time.Time, present bool)` is the client's `Request-Start` metadata (milliseconds since the Unix epoch). `present` is false when the metadata is missing or invalid; an invalid value is logged at debug level and never rejects the request. It is found whichever way the transport spells the key (REST `Request-Start`, gRPC `request-start`) because the server lowercases all metadata keys (see [Request Metadata](#request-metadata)).
- `ctx.RequestReceived() time.Time` is when the server received the request. It is generated by the server (the client never sends it), is stamped before token validation, and is always set.

```go
if start, ok := ctx.RequestStart(); ok && ctx.RequestReceived().Sub(start) > 5*time.Second {
    return catena.StatusWithCode(catena.StatusCodeDeadlineExceeded, "request took too long to arrive")
}
```

The raw metadata also remains in `ctx.Metadata`. Because the two timestamps come from different clocks, allow for client/server clock skew when choosing a threshold.

## Request Metadata

`HandlerContext.Metadata` holds the request metadata (for example, headers). The server lowercases every key once, when it builds the `HandlerContext`, so handlers see the same keys on every transport (REST canonicalizes header names as `Request-Start`, gRPC metadata is already lowercase `request-start`). Handlers can use a plain lowercase lookup or a case-insensitive helper:

```go
values := ctx.Metadata["request-start"]          // direct lookup, lowercase key
first, ok := ctx.MetadataValue("Request-Start")  // first value; ok is false if absent or empty
all := ctx.MetadataValues("Request-Start")       // all values in order, nil if absent
```

The value slices are copies, so a handler cannot affect the transport's metadata. Custom transports may pass keys in any case in `TransportContext.Metadata`. Keys that differ only in case are merged with values appended in sorted order of the original keys; a transport that cares about the order of values across differently-cased keys should merge them itself first.

## Choosing Transports

- Use `rest.Transport` for browser-first and JSON/HTTP workflows
- Use `grpc.Transport` for service-to-service and protobuf-native workflows
- Register both when you want one server process to expose both APIs

## Defaults

- REST default port: `9080`
- gRPC default port: `6254`
- gRPC reflection default: disabled
- gRPC health service (`grpc.health.v1`) default: enabled
- TLS default: disabled on both transports

## TLS

Both transports support optional server-side TLS, configured independently via the `TLS` field on their options structs. Example:

```go
grpcOpts := grpc.DefaultOptions()
grpcOpts.TLS.Enabled = true
grpcOpts.TLS.CertFile = "/etc/catena/certs/server.crt"
grpcOpts.TLS.KeyFile = "/etc/catena/certs/server.key"
grpcTransport := grpc.NewTransport(grpcOpts)

restOpts := rest.DefaultOptions()
restOpts.TLS.Enabled = true
restOpts.TLS.CertFile = "/etc/catena/certs/server.crt"
restOpts.TLS.KeyFile = "/etc/catena/certs/server.key"
restOpts.TLS.ClientCAFile = "/etc/catena/certs/clients-ca.crt"
restOpts.TLS.MutualAuth = true // require client certificates (mTLS)
restTransport := rest.NewTransport(restOpts)
```

- `CertFile` and `KeyFile` are required when `Enabled` is true; a missing or unreadable file causes transport startup to fail rather than silently serving plaintext.
- `MutualAuth` requires clients to present a certificate signed by the CA bundle in `ClientCAFile`.
- The minimum accepted protocol version is TLS 1.2.
- When loading options from env/CLI via `config.InitOptions`, the corresponding inputs are `{PREFIX}_REST_TLS_*` / `--rest-tls-*` and `{PREFIX}_GRPC_TLS_*` / `--grpc-tls-*` (see `pkg/config/README.md`).
## Logging

Transports log through the logger you give the server; they never create one of
their own and the SDK never calls `slog.SetDefault`.

- Set `catena.ServerOptions.Logger` to any `*slog.Logger` you already have.
- Leave it `nil` and the SDK is silent: transports discard their log records
  instead of writing to `slog.Default()` or stderr.

This covers transports only. The connection-props HTTP server is started by
the application, not by the Catena server, and reads `DashboardOptions.Logger`
instead. Setting only `ServerOptions.Logger` leaves connection-props silent.

The optional `pkg/logger` package is a convenience builder for the SDK's
prebuilt console/file handlers if you do not already have a logger:

```go
logOptions := logger.DefaultOptions()
logOptions.AppName = "my-app"
logOptions.WriteToConsole = true
logOptions.Level = logger.LevelInfo
log, closeLog, err := logger.New(logOptions)
if err != nil {
    panic(err)
}
defer closeLog()
options := catena.DefaultServerOptions()
options.Logger = log
srv, err := catena.NewServer(options)
if err != nil {
    panic(err)
}
```

Transport-level verbosity is therefore controlled by the handler and level of
the logger you inject, not by any SDK-global setting.

## Related Docs

- `REST.md` for REST transport details and endpoints
- `GRPC.md` for gRPC transport details and RPC coverage
