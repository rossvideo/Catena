# Catena Go SDK Config System

## Introduction

The Catena SDK is built around typed options structs that are passed into SDK constructors and setup functions.

This config package provides a convenient way to populate those options from environment variables and command-line flags.

Using this package is optional:

- Use it when you want a standard env/CLI loading path with defaults and precedence already handled.
- Skip it when you already have your own configuration system; in that case, populate the same options structs yourself and pass them directly to SDK APIs.

This package builds runtime configuration from:

- code defaults
- environment variables
- command-line flags

Precedence is:

1. command-line flags
2. environment variables
3. defaults

## Entry Points

- `InitOptions(appName, args, initOpts...)`

By default, `InitOptions` uses the `CATENA_*` environment variable prefix.

Optional `InitOption` values let callers customize behavior:

- `WithPrefix("MYAPP")` to use `MYAPP_*` env variables.
- `WithDefaults(customDefaults)` to replace the baseline defaults before env/CLI overrides.
- `WithSuppressedInputs("flag-name", ...)` to suppress both env and CLI for selected inputs.
- `WithOnlyInputs("flag-name", "prefix-*", ...)` to load only the selected inputs and suppress all others.

## Basic Usage

```go
package main

import (
	"errors"
	"os"

	"github.com/rossvideo/catena/sdks/go/pkg/config"
)

func main() {
	opts, err := config.InitOptions("my-app", os.Args[1:])
	if err != nil {
		if errors.Is(err, config.ErrHelp) {
			os.Exit(0)
		}
		// InitOptions already prints help/errors consistently.
		os.Exit(1)
	}

	_ = opts
}
```

## Functional Options

### Custom Env Prefix

```go
opts, err := config.InitOptions(
	"my-app",
	os.Args[1:],
	config.WithPrefix("MYAPP"),
)
```

This reads values from env vars like `MYAPP_LOG_LEVEL`, `MYAPP_USE_GRPC`, etc.

### Custom Defaults

```go
customDefaults := catena.DefaultRuntimeOptions()
customDefaults.Server.MaxConnections = 250
customDefaults.Logger.Level = slog.LevelDebug

opts, err := config.InitOptions(
	"my-app",
	os.Args[1:],
	config.WithDefaults(customDefaults),
)
```

Use this when your app wants different baseline behavior while still keeping the same env/CLI override model.

### Suppressed Inputs

```go
opts, err := config.InitOptions(
	"my-app",
	os.Args[1:],
	config.WithSuppressedInputs(
		"max-connections",
		"log-level",
	),
)
```

Suppressed inputs are matched by CLI flag name.

- The suppressed flags are not registered in `--help` output.
- Their corresponding environment variables are ignored.
- If a user still passes a suppressed CLI flag explicitly, it is treated as an unknown flag by Go's `flag` parser.
- Suppressing `log-level` also hides the `-v`, `-vv` and `-vvv` shorthands.

### Only Inputs (allowlist)

```go
opts, err := config.InitOptions(
	"my-tool",
	os.Args[1:],
	config.WithOnlyInputs(
		"use-grpc", "use-rest",
		"grpc-port", "rest-port",
		"grpc-tls-*", "rest-tls-*",
	),
)
```

`WithOnlyInputs` is the inverse of `WithSuppressedInputs`: every input not listed is suppressed, so options added to the SDK later stay hidden without updating the list.

- Names are matched by CLI flag name and may use `path.Match` wildcards such as `grpc-tls-*`.
- If a name is in both `WithOnlyInputs` and `WithSuppressedInputs`, it is suppressed.
- Calling `WithOnlyInputs()` with no names suppresses everything.

## Example Scenarios

### Cloud / env-first

```bash
export CATENA_USE_GRPC=true
export CATENA_USE_REST=false
export CATENA_MAX_CONNECTIONS=500
export CATENA_AUTHZ=true
export CATENA_JWT_ISSUER=https://issuer.example.com
export CATENA_JWT_AUDIENCE=catena-api
export CATENA_LOG_LEVEL=info
```

Then run your binary normally. No CLI flags are required.

### Local testing / CLI overrides

```bash
CATENA_MAX_CONNECTIONS=100 ./my-app \
  --max-connections=20 \
  --dev \
  --use-grpc \
  --log-level=debug
```

In this case, `--max-connections=20` overrides `CATENA_MAX_CONNECTIONS=100`.

### App-specific defaults with standard override behavior

```go
customDefaults := catena.DefaultRuntimeOptions()
customDefaults.Server.MaxConnections = 250

opts, err := config.InitOptions(
	"my-app",
	os.Args[1:],
	config.WithDefaults(customDefaults),
)
```

If you then set `CATENA_MAX_CONNECTIONS=500`, env overrides `250`.
If you also pass `--max-connections=20`, CLI overrides env.

### Hardcoded app values without misleading config surface

If your application always computes or hardcodes certain values at runtime,
you can suppress those inputs so they do not appear configurable.

```go
opts, err := config.InitOptions(
	"my-app",
	os.Args[1:],
	config.WithSuppressedInputs("max-connections", "log-level"),
)

// Application decides these values directly.
opts.Server.MaxConnections = deriveConnectionLimit()
opts.Logger.Level = slog.LevelInfo
```

This keeps runtime behavior and help output aligned with what the app actually accepts.

## RuntimeOptions Shape

`RuntimeOptions` includes:

- transport toggles (`UseGrpc`, `UseRest`)
- `ServerOptions`
- `LoggerOptions`

Defaults are defined in:

- `DefaultRuntimeOptions`
- `DefaultServerOptions`
- `DefaultJwtValidationOptions`
- `DefaultLoggerOptions`
- `DefaultDashboardOptions`

## Logging

`LoggerOptions` only *describes* a logger; it does not install one. Build a
`*slog.Logger` from it with `logger.New` and inject that logger into the SDK
through `ServerOptions.Logger` and `DashboardOptions.Logger`:

```go
opts, err := config.InitOptions("my-app", os.Args[1:])
if err != nil {
	panic(err)
}
log, closeLog, err := logger.New(opts.Logger)
if err != nil {
	panic(err)
}
defer closeLog()

opts.Server.Logger = log
opts.Dashboard.Logger = log

srv, err := catena.NewServer(opts.Server)
if err != nil {
	panic(err)
}
```

Key points:

- The SDK never calls `slog.SetDefault`. Your application's global logger is
  left untouched, and `pkg/logger` is optional: if you already have a
  `*slog.Logger`, assign it directly and skip `logger.New`.
- `ServerOptions.Logger` is the hand-off for the server and everything the
  server starts: heartbeat, the connection queue, and the transports. The
  server tags each of those with its own component.
- The DashBoard connection-props server is the exception. Set `DashboardOptions.Logger` 
  as well, or that server stays silent.
- `Logger` field is excluded from env/CLI loading (`env:"-"`). Log *behavior*
  is configured declaratively through `LoggerOptions` (level, console/file
  output, JSON, silent) and the supplied convenience logger.
- A nil `Logger` on either options struct means silent: that server
  discards its log records rather than falling back to `slog.Default()`.
- `closeLog` releases the log file handle when `WriteToFile` is enabled; defer
  it for the lifetime of the process.

## Structured Logging

`RuntimeOptions` implements `slog.LogValuer` via `LogValue()`.

That means you can safely log config in structured form:

```go
log.Info("startup config", "options", opts)
```

The logged payload is an explicit allow-list of fields from `RuntimeOptions`.
This gives a leak-resistant pattern: only fields included in `LogValue()` are emitted.
There are currently no secret fields in options, but this model protects future growth by default.

## Supported Environment Variables and Flags

All options can be configured via env and CLI.

### Runtime

- `PREFIX_USE_GRPC` <-> `--use-grpc`
- `PREFIX_USE_REST` <-> `--use-rest`

### REST Transport

- `PREFIX_REST_PORT` <-> `--rest-port`
- `PREFIX_REST_TLS_ENABLED` <-> `--rest-tls-enabled`
- `PREFIX_REST_TLS_CERT_FILE` <-> `--rest-tls-cert-file`
- `PREFIX_REST_TLS_KEY_FILE` <-> `--rest-tls-key-file`
- `PREFIX_REST_TLS_CLIENT_CA_FILE` <-> `--rest-tls-client-ca-file`
- `PREFIX_REST_TLS_MUTUAL_AUTH` <-> `--rest-tls-mutual-auth`
- `PREFIX_REST_ALLOWED_ORIGINS` <-> `--rest-allowed-origins` (comma-separated; empty disables CORS)
- `PREFIX_REST_EXTRA_ALLOWED_HEADERS` <-> `--rest-extra-allowed-headers`
- `PREFIX_REST_EXTRA_ALLOWED_METHODS` <-> `--rest-extra-allowed-methods`
- `PREFIX_REST_CORS_MAX_AGE` <-> `--rest-cors-max-age` (Go duration, e.g. `10m`)
- `PREFIX_REST_READ_TIMEOUT` <-> `--rest-read-timeout` (Go duration, default `15s`; zero means no timeout)
- `PREFIX_REST_READ_HEADER_TIMEOUT` <-> `--rest-read-header-timeout` (Go duration, default `10s`; zero falls back to the read timeout)
- `PREFIX_REST_WRITE_TIMEOUT` <-> `--rest-write-timeout` (Go duration, default `0`; zero means no timeout)
- `PREFIX_REST_IDLE_TIMEOUT` <-> `--rest-idle-timeout` (Go duration, default `120s`; zero falls back to the read timeout)
- `PREFIX_REST_MAX_HEADER_BYTES` <-> `--rest-max-header-bytes` (default `1048576`; zero uses the `net/http` default)
- `PREFIX_REST_MAX_BODY_BYTES` <-> `--rest-max-body-bytes` (zero allows no body; negative disables the limit)
- `PREFIX_REST_MAX_ASSET_BODY_BYTES` <-> `--rest-max-asset-body-bytes` (asset POST/PUT only; zero allows no body; negative disables the limit)
- `RestOptions.Fallback` (`http.HandlerFunc`) is code-only. It is not an environment variable or flag; assign it in code before constructing the REST transport. Nil leaves the transport's default 404.

### gRPC Transport

Message size, concurrent-stream, and keepalive settings are passed straight through to grpc-go. The grpc-go docs are authoritative for zero values and library defaults. Negative durations are rejected from the environment and flags. The gRPC transport also rejects a `MaxConnectionAge` below 10ns, including a negative value set in code. Zero is allowed.

- `PREFIX_GRPC_PORT` <-> `--grpc-port`
- `PREFIX_GRPC_REFLECTION` <-> `--grpc-reflection`
- `PREFIX_GRPC_DISABLE_HEALTH` <-> `--grpc-disable-health` (the standard `grpc.health.v1` service is enabled unless this is set)
- `PREFIX_GRPC_TLS_ENABLED` <-> `--grpc-tls-enabled`
- `PREFIX_GRPC_TLS_CERT_FILE` <-> `--grpc-tls-cert-file`
- `PREFIX_GRPC_TLS_KEY_FILE` <-> `--grpc-tls-key-file`
- `PREFIX_GRPC_TLS_CLIENT_CA_FILE` <-> `--grpc-tls-client-ca-file`
- `PREFIX_GRPC_TLS_MUTUAL_AUTH` <-> `--grpc-tls-mutual-auth`
- `PREFIX_GRPC_MAX_RECV_MSG_SIZE` <-> `--grpc-max-recv-msg-size` (bytes; default 4 MiB)
- `PREFIX_GRPC_MAX_SEND_MSG_SIZE` <-> `--grpc-max-send-msg-size` (bytes; default 4 MiB)
- `PREFIX_GRPC_MAX_CONCURRENT_STREAMS` <-> `--grpc-max-concurrent-streams` (in-flight RPCs per connection; default 100)
- `PREFIX_GRPC_MAX_CONNECTION_IDLE` <-> `--grpc-max-connection-idle` (Go duration; default `15m`)
- `PREFIX_GRPC_MAX_CONNECTION_AGE` <-> `--grpc-max-connection-age` (Go duration; default 0)
- `PREFIX_GRPC_MAX_CONNECTION_AGE_GRACE` <-> `--grpc-max-connection-age-grace` (Go duration; default 0)
- `PREFIX_GRPC_KEEPALIVE_TIME` <-> `--grpc-keepalive-time` (Go duration; default `2h`)
- `PREFIX_GRPC_KEEPALIVE_TIMEOUT` <-> `--grpc-keepalive-timeout` (Go duration; default `20s`)
- `PREFIX_GRPC_KEEPALIVE_MIN_TIME` <-> `--grpc-keepalive-min-time` (Go duration; default `5m`)
- `PREFIX_GRPC_KEEPALIVE_PERMIT_WITHOUT_STREAM` <-> `--grpc-keepalive-permit-without-stream` (default false)

### Server

- `PREFIX_MAX_CONNECTIONS` <-> `--max-connections`
- `PREFIX_DEV_MODE` <-> `--dev`
- `PREFIX_AUTHZ` <-> `--authz`

### JWT

When authorization is enabled, an access token is rejected unless it carries `iss`, `sub`, `aud`, `exp`, `nbf`, `iat`, `jti`, and `scope`, and at least one of `azp` and `client_id`. `sid` may be omitted. `scope` must be a string and may be empty. `aud` may be a string or an array of strings. `jti` is not checked as a UUID. These presence and type checks always run. There is no option to turn one of them off.

`exp` must not have passed, `nbf` must have been reached, and `iat` must not be in the future. `JwtValidationOptions.Leeway` applies to all three.

When authorization is enabled, `NewServer` validates the `JwtValidationOptions` and returns an error unless `--jwt-issuer` and at least one `--jwt-audience` are set. The error names the missing field. Neither has a sensible default, and therefore must be set manually. This also applies with `--jwt-insecure-skip-signature-validation`. It does not apply with `--authz=false`, where no token is checked.

`iss` must equal the issuer set with `--jwt-issuer`. `aud` may be a string or an array of strings, and an empty string or empty array counts as missing. `--jwt-audience` takes a comma-separated list. By default a token passes when its `aud` contains all of the listed audiences. Set `--jwt-audience-match=any` to require only one of the listed audience to match.

`--jwt-insecure-skip-signature-validation` turns off signature verification only. Time checks, the issuer and audience comparison, and the required-claim checks stay on.

- `PREFIX_JWT_ISSUER` <-> `--jwt-issuer`
- `PREFIX_JWT_AUDIENCE` <-> `--jwt-audience` (comma-separated)
- `PREFIX_JWT_AUDIENCE_MATCH` <-> `--jwt-audience-match` (`any` or `all`; default `all`)
- `PREFIX_JWT_LEEWAY` <-> `--jwt-leeway`
- `PREFIX_JWT_INSECURE_SKIP_SIGNATURE_VALIDATION` <-> `--jwt-insecure-skip-signature-validation`
- `PREFIX_JWT_STARTUP_RETRY_MAX_ELAPSED` <--> `jwt-startup-retry-max-elapsed`

### DashBoard Connection Props

- `PREFIX_DASHBOARD_SERVICE_HOSTNAME` <-> `--dashboard-service-hostname`
- `PREFIX_DASHBOARD_PORT` <-> `--dashboard-port`
- `PREFIX_DASHBOARD_SERVICE_PORT` <-> `--dashboard-service-port`
- `PREFIX_DASHBOARD_SERVICE_TLS_ENABLED` <-> `--dashboard-service-tls-enabled`
- `PREFIX_DASHBOARD_PROTOCOL` <-> `--dashboard-protocol`
- `PREFIX_DASHBOARD_SERVICE_NAME` <-> `--dashboard-service-name`
- `PREFIX_DASHBOARD_NODE_NAME` <-> `--dashboard-node-name`
- `PREFIX_DASHBOARD_NODE_ID` <-> `--dashboard-node-id`
- `PREFIX_DASHBOARD_ENDPOINT` <-> `--dashboard-endpoint`

### Logger

- `PREFIX_SILENT` <-> `--silent`
- `PREFIX_LOG_DIR` <-> `--log-dir`
- `PREFIX_LOG_LEVEL` <-> `--log-level`
- `PREFIX_LOG_TO_FILE` <-> `--log-to-file`
- `PREFIX_LOG_TO_CONSOLE` <-> `--log-to-console`
- `PREFIX_LOG_USE_JSON` <-> `--log-use-json`

### Verbosity Shortcuts

- `-v` sets warn
- `-vv` sets info
- `-vvv` sets debug

If `--log-level` is explicitly set, it takes priority over these shortcuts.

## Transport TLS

The REST and gRPC transports each accept an independent `TLSOptions` (`Rest.TLS` / `Grpc.TLS`), so one can run with TLS while the other runs plaintext. All file options take full paths to PEM-encoded files.

- `*_TLS_ENABLED`: turn TLS on for that transport's listener (default off).
- `*_TLS_CERT_FILE` / `*_TLS_KEY_FILE`: server certificate and private key. Both are required when TLS is enabled; the transport fails to start if either is missing or unreadable.
- `*_TLS_MUTUAL_AUTH`: require clients to present a certificate signed by the CA in `*_TLS_CLIENT_CA_FILE` (mTLS, default off).
- `*_TLS_CLIENT_CA_FILE`: client CA bundle. Required when mutual auth is enabled; ignored otherwise.

Example:

```bash
export CATENA_GRPC_TLS_ENABLED=true
export CATENA_GRPC_TLS_CERT_FILE=/etc/catena/certs/server.crt
export CATENA_GRPC_TLS_KEY_FILE=/etc/catena/certs/server.key
```

Note: `PREFIX_DASHBOARD_SERVICE_TLS_ENABLED` only controls what is *advertised* to DashBoard; it does not enable TLS on any listener. When you enable transport TLS on the service advertised to DashBoard, set `PREFIX_DASHBOARD_SERVICE_TLS_ENABLED=true` as well so the advertisement matches.

## Parsing Notes

- bool CLI flags use Go's standard bool parser.
- for any bool option that defaults to true, disable it with `--flag=false` (for example, `--authz=false`).
- bool CLI values accepted: `true`, `false`, `1`, `0`, `t`, `f` (case-insensitive)
- bool env values accepted: `true`, `1`, `yes`, `on`, `false`, `0`, `no`, `off`
- the loader always registers flags first so help output is complete
- environment parse failures are surfaced as errors
- help requests return `ErrHelp`
- suppressed inputs are intentionally excluded from both env and CLI handling

## Testing

Use `t.Setenv` to set temporary environment values in tests. `t.Setenv` restores previous values automatically when the test ends.
