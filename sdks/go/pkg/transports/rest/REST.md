# REST Transport

`rest.Transport` exposes Catena handlers over HTTP and Server-Sent Events (SSE).

## Import
```go
import "github.com/rossvideo/catena/sdks/go/pkg/transports/rest"
```

## Constructor

```go
restTransport := rest.NewTransport(rest.DefaultOptions())
// or start from the defaults and customize
opts := rest.DefaultOptions()
opts.Port = 9080
restTransport := rest.NewTransport(opts)
```

Register it on the shared server:

```go
srv := catena.NewServer(100)
if err := srv.RegisterTransport(restTransport); err != nil {
    panic(err)
}
```

## TLS

The listener serves HTTPS when `Options.TLS.Enabled` is true:

```go
opts := rest.DefaultOptions()
opts.TLS.Enabled = true
opts.TLS.CertFile = "/etc/catena/certs/server.crt" // PEM server certificate
opts.TLS.KeyFile = "/etc/catena/certs/server.key"  // PEM private key
// Optional mutual TLS (client certificate verification):
// opts.TLS.ClientCAFile = "/etc/catena/certs/clients-ca.crt"
// opts.TLS.MutualAuth = true
restTransport := rest.NewTransport(opts)
```

Behavior:

- `CertFile` and `KeyFile` are required when TLS is enabled; `Start` returns an error if either is missing, unreadable, or invalid PEM.
- With `MutualAuth`, clients must present a certificate signed by the CA bundle in `ClientCAFile` or the TLS handshake is rejected.
- Minimum accepted protocol version is TLS 1.2.
- Env/CLI configuration: `{PREFIX}_REST_TLS_ENABLED`, `{PREFIX}_REST_TLS_CERT_FILE`, `{PREFIX}_REST_TLS_KEY_FILE`, `{PREFIX}_REST_TLS_CLIENT_CA_FILE`, `{PREFIX}_REST_TLS_MUTUAL_AUTH` (flags `--rest-tls-*`).

## CORS

CORS is **off by default**. `AllowedOrigins` nil or empty means the transport emits no CORS headers and does not answer preflight `OPTIONS`. Leave it off when a gateway or reverse proxy already injects CORS, so responses are not doubled.

Enable it for a **direct browser-to-device** connection:

```go
opts := rest.DefaultOptions()
opts.AllowedOrigins = []string{"https://ui.example.com"}
// or permissive:
// opts.AllowedOrigins = []string{"*"}
restTransport := rest.NewTransport(opts)
```

Configuration:

- `{PREFIX}_REST_ALLOWED_ORIGINS` / `--rest-allowed-origins` — comma-separated exact origins. `*` allows any origin. Empty disables CORS (`--rest-allowed-origins=` is off).
- `{PREFIX}_REST_EXTRA_ALLOWED_HEADERS` / `--rest-extra-allowed-headers` — additive; unioned with `Content-Type`, `Authorization`, `Accept`, `Language-Code`, `Detail-Level`, `Request-Start` (parsed for handlers by the server; see `HandlerContext.RequestStart()` in the transports README).
- `{PREFIX}_REST_EXTRA_ALLOWED_METHODS` / `--rest-extra-allowed-methods` — additive; unioned with `GET`, `POST`, `PUT`, `DELETE`, `OPTIONS`.
- `{PREFIX}_REST_CORS_MAX_AGE` / `--rest-cors-max-age` — Go duration value (default `10m`). Used only when CORS is enabled. Units default to seconds if unspecified.

Behavior when enabled:

- Preflight `OPTIONS` returns `204` with `Allow-Methods`, `Allow-Headers`, and `Max-Age`.
- `*` in the origin list wins: responses use literal `Access-Control-Allow-Origin: *` and no `Vary`.
- Otherwise the request `Origin` is echoed only on exact string match, with `Vary: Origin`. `Origin: null` is never allowed. Prefix/substring matches are rejected.
- `Access-Control-Allow-Credentials` is never set, auth is JWT bearer only.

## Implemented Endpoints

Core routes:

- `GET /st2138-api/v1/{slot}` - DeviceRequest equivalent (unary; aggregates the component stream into one device)
- `GET /st2138-api/v1/{slot}/stream` - SSE DeviceRequest component stream
- `GET /st2138-api/v1/{slot}/value/{oid}` - GetValue
- `PUT /st2138-api/v1/{slot}/value/{oid}` - SetValue
- `PUT /st2138-api/v1/{slot}/values` - SetValues (MultiSetValue)
- `GET /st2138-api/v1/{slot}/param/{oid...}` - GetParam (full param: metadata + value; forwarded to GetComponent with kind PARAM)
- `GET /st2138-api/v1/{slot}/component/{kind}/{oid...}` - GetComponent (one param, constraint, menu, command, or language pack; `kind` is `PARAM`, `CONSTRAINT`, `MENU`, `COMMAND`, or `LANGUAGE_PACK`)
- `GET /st2138-api/v1/{slot}/asset/{oid}` - ExternalObjectRequest equivalent (ReadAsset; unary, aggregates the chunk stream into one asset)
- `GET /st2138-api/v1/{slot}/asset/{oid}/stream` - SSE ReadAsset chunk stream
- `POST /st2138-api/v1/{slot}/asset/{oid}` - CreateAsset (store a new asset, returns 204)
- `PUT /st2138-api/v1/{slot}/asset/{oid}` - UpdateAsset (replace an asset, returns 204)
- `DELETE /st2138-api/v1/{slot}/asset/{oid}` - DeleteAsset (remove an asset, returns 204)
- `POST /st2138-api/v1/{slot}/command/{oid}` - ExecuteCommand (unary; add `?respond=true` to receive a response)
- `POST /st2138-api/v1/{slot}/command/{oid}/stream` - SSE ExecuteCommand response stream
- `GET /st2138-api/v1/{slot}/param-info/{oid...}` - unary param info
- `GET /st2138-api/v1/{slot}/param-info/{oid...}/stream` - SSE param info stream (add `?recursive` to walk the subtree)
- `GET /st2138-api/v1/connect` - SSE push updates
- `GET /st2138-api/v1/access` - RefreshToken (extends this session's live streams with a new token)
- `POST /st2138-api/v1/access` - RevokeAccess (not implemented, returns 501)
- `GET /st2138-api/v1/devices` - populated slots
- `GET /st2138-api/v1/health` - health check

Fallback and root behavior:

- `RestOptions.Fallback` supports custom routes outside ST2138 routes. It is assigned in code, not loaded from the environment or flags, and must be set before `NewTransport`. The handler writes its own response.
- Unknown routes return `NOT_FOUND` when `Fallback` is nil

## Handler Mapping

REST routes invoke handlers registered on `catena.Server`:

- Device routes -> `RegisterGetDeviceHandler` (both the unary and `/stream` routes invoke the same streaming handler)
- Value routes -> `RegisterGetValueHandler`, `RegisterSetValueHandler` (the set route delivers a one-element `[]SetValueEntry`)
- Param route -> `RegisterGetComponentHandler` (invoked with kind `PARAM`; the response is unwrapped to the param)
- Component route -> `RegisterGetComponentHandler`
- Values route -> `RegisterSetValueHandler` (delivers the full `[]SetValueEntry` for atomic application)
- Asset routes -> `RegisterReadAssetHandler` (GET, both unary and `/stream`), `RegisterCreateAssetHandler` (POST), `RegisterUpdateAssetHandler` (PUT), `RegisterDeleteAssetHandler` (DELETE)
- Command routes -> `RegisterExecuteCommandHandler` (both the unary and `/stream` routes invoke the same streaming handler)
- Param-info routes -> `RegisterParamInfoHandler` (both the unary and `/stream` routes invoke the same streaming handler)

## Streaming Responses (SSE)

Device, asset read, param-info, and command each expose a unary route and a
`/stream` route. The transport adapts the underlying response stream to the
requested shape: the unary route collapses the stream to a single JSON body,
while the `/stream` route emits Server-Sent Events.

SSE framing:

- Each chunk is written as one `data: <json>\n\n` frame and flushed immediately.
- Response headers (`Content-Type: text/event-stream`) and the `200` status are
  written lazily on the first chunk, so an error raised before the first chunk
  can still return a normal HTTP error status.
- A stream that produces no chunks yields a well-formed empty SSE `200` response
  (no `data:` frames).

Mid-stream errors (`SseError`):

- Once a chunk has been sent the `200` is committed and the HTTP status can no
  longer change, so a later error is reported in-band as an SSE `event: error`
  frame whose data is `{"code": <http-status>, "message": <text>}`.
- The detailed message is only exposed in dev mode; otherwise it is generalized
  to the standard HTTP status text (and omitted when blank).

Device routes:

- The unary route aggregates the device and components the handler sends
  through its `catena.DeviceStream` (carried as `DeviceComponent` chunks) back
  into one complete device JSON body: the `device` chunk is the base, and later
  `param` / `shared_constraint` / `menu` / `command` / `language_pack` chunks
  are merged into the corresponding device maps. A success with no chunks is
  reported as an internal error.
- The `/stream` route forwards each `DeviceComponent` as one SSE frame.

Asset routes:

- The unary GET aggregates the handler's chunk stream into one
  `external_object_payload` JSON body: metadata, digest, cachable, and the
  payload encoding come from the first chunk, and the embedded payload bytes of
  every chunk are concatenated in send order. A success with no chunks is
  reported as an internal error.
- The `/stream` route forwards each `ExternalObjectPayload` chunk as one SSE
  frame; the client concatenates the embedded payload bytes. `?compression=` is
  not supported on the streaming route (transcoding needs the whole payload).

Param-info routes:

- The unary route requires an fqoid, is never recursive, and returns a single
  JSON param-info object.
- The `/stream` route accepts `?recursive` to walk the subtree.

Command routes:

- The request body is the command payload (a JSON value). An empty body is
  valid and is treated as "no value" (a nil payload), bypassing body
  validation; a non-empty body is fully validated and unmarshalled. Emptiness
  is determined by the body itself, not the `Content-Length` header.
- `respond` defaults to `false`; only `?respond=true` opts into receiving
  responses, and `respond` is passed through to the handler.
- The unary route replies with the final `CommandResponse` from the stream, or an
  explicit `no_response` when `respond=false` or nothing was produced.
- The `/stream` route forwards every `CommandResponse`.

## SSE Push Updates

`GET /st2138-api/v1/connect` receives updates from server broadcasts.

Connection lifecycle details:

- On connect, the transport registers with the runtime via `RegisterTransportConnection(owner)`.
- It then forwards each message from `connection.Updates` to the SSE stream.
- The handler ends the stream when `connection.Done` is closed, and deregisters via `DeregisterConnection(connID)` when it exits. `Done` closes for server shutdown and for token expiry.
- On token expiry the HTTP status is already `200`, so the handler writes one last SSE error event and ends the stream: `event: error` with `"code": 401`. In dev mode the message is `"Token expired"`; otherwise it is `"Unauthorized"`. Server shutdown ends the stream without that event.
- A token whose effective expiry (`exp` plus the validator leeway) has already passed is rejected at registration with HTTP 401, and no event stream is started. A token still inside the leeway window is accepted and stays open until that effective expiry. With authorization disabled, the stream has no token expiry.
- A client keeps a stream open past its token's expiry by calling `GET /st2138-api/v1/access` with a new token before the old one expires (see below). The stream is never reopened.
- With authorization enabled, `connect` records the connection's identity from the registering token (the `sid` claim, or else `sub` plus `azp`/`client_id`). A token that carries neither is rejected with HTTP 401.

## Refreshing a Token

An access token may live for minutes but an SSE stream does not. `GET /st2138-api/v1/access` (the `RefreshToken` operation in `Access.yaml`) extends the caller's live streams without reconnecting.

- The new token goes in the `Authorization` header, like on every other request. It is validated the same way. A missing or invalid token returns 401. A token with no read scope returns 403. Nothing about the previous token is sent.
- `reason` is an optional query parameter and an SDK extension: `Access.yaml` defines no request parameters for this operation. The server logs it, together with how many connections matched, but never logs the token or its claims.
- The server finds the connections to extend from the new token alone: the `sid` claim if present, otherwise `sub` plus the client id (`azp`, or `client_id` where `azp` is absent).
- Every live connection with that identity has its expiry moved to the new token's expiry (`exp` plus the validator leeway), even if that is earlier than before, and its scopes are replaced by the new token's, whether they narrow or widen. Connections of any other identity are untouched. Closing and already-expired connections are never extended.
- `connected: false` means the refresh matched no live connection, so no stream was extended. Any streams the client still holds stay open until their current expiry and then close. The client should open a new stream with the new token before that. It is a successful response, not an error.
- `connected: true` and `exp: 0` means the connection has no expiry. Stop refreshing. That is what authorization-disabled servers always return, and they do it without validating a token. Returning `connected: false` there would make a compliant client reconnect forever.
- The `exp` in the response is the new token's raw `exp` claim. The time the server actually stores is that claim plus the validator leeway.

Why owner is required for registration:

- The runtime tags each connection with the registering transport instance (`owner`).
- That allows `ShutdownTransportConnections(owner)` to clean up only REST-owned streams when REST is deregistered or shut down.
- gRPC and REST can run side-by-side without cross-transport stream interruption.

Server side:

```go
srv.BroadcastUpdate(slot, "product/version", "1.2.3")
```

Client side:

```javascript
const source = new EventSource("http://localhost:9080/st2138-api/v1/connect");
source.onmessage = (event) => {
  const update = JSON.parse(event.data);
  console.log(update);
};
```

## Error Mapping

Catena status codes are mapped to HTTP status codes using `ToHTTPStatus`.

Examples:

- `OK` -> `200`
- `NO_CONTENT` -> `204`
- `INVALID_ARGUMENT` -> `400`
- `NOT_FOUND` -> `404`
- `METHOD_NOT_ALLOWED` -> `405`
- `UNIMPLEMENTED` -> `501`

In production mode, error payload messages are sanitized to HTTP status text.

## Asset Compression

Unary asset reads support optional payload transcoding via query parameter:

- `GET /st2138-api/v1/{slot}/asset/{oid}?compression=<encoding>`

Transcoding is applied to the fully assembled payload after chunk aggregation.
If the requested encoding is invalid or transcoding fails, the transport
returns a Catena error mapped to HTTP. The `/stream` route does not support
`?compression=`.

## Graceful Shutdown

The parent `catena.Server` handles transport shutdown and active connection cleanup:

```go
srv.Shutdown(ctx)
srv.Wait()
```

You can deregister REST independently:

```go
_ = srv.DeregisterTransport(ctx, rest)
```

REST shutdown behavior:

- REST starts HTTP server shutdown and also requests `ShutdownTransportConnections(ctx, owner)` to signal REST-owned SSE connections to exit.
- Transports that do not use runtime-managed streams can skip this step.
- Server-level shutdown still acts as a final force-drain safety net.

Context contract:

- `Start(ctx, runtime)` includes `ctx` for future-proof, context-aware transport lifetime management.
- `Shutdown(ctx)` must treat `ctx` as a hard deadline/cancel signal and MUST return by that deadline.

Caller guidance:

- Prefer `context.WithTimeout` for shutdown contexts so teardown remains bounded and predictable.
