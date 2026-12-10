/*
 * Copyright 2026 Ross Video Ltd
 *
 * Redistribution and use in source and binary forms, with or without
 * modification, are permitted provided that the following conditions are met:
 *
 * 1. Redistributions of source code must retain the above copyright notice,
 * this list of conditions and the following disclaimer.
 *
 * 2. Redistributions in binary form must reproduce the above copyright notice,
 * this list of conditions and the following disclaimer in the documentation
 * and/or other materials provided with the distribution.
 *
 * 3. Neither the name of the copyright holder nor the names of its
 * contributors may be used to endorse or promote products derived from this
 * software without specific prior written permission.
 *
 * THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
 * AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
 * IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE
 * ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE
 * LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR
 * CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF
 * SUBSTITUTE GOODS OR SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS
 * INTERRUPTION) HOWEVER CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN
 * CONTRACT, STRICT LIABILITY, OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE)
 * ARISING IN ANY WAY OUT OF THE USE OF THIS SOFTWARE, EVEN IF ADVISED OF THE
 * POSSIBILITY OF SUCH DAMAGE.
 */

/**
 * @brief Configuration structures
 * @file config.go
 * @copyright Copyright © 2026 Ross Video Ltd
 * @author Andrew Brown (andrew.brown@rossvideo.com)
 * @date 2026-05-29
 */

package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type RuntimeOptions struct {
	UseGrpc   bool `env:"USE_GRPC" flag:"use-grpc"`
	UseRest   bool `env:"USE_REST" flag:"use-rest"`
	Rest      RestOptions
	Grpc      GrpcOptions
	Server    ServerOptions
	Logger    LoggerOptions
	Dashboard DashboardOptions
}

// TLSOptions configures optional TLS for a transport listener.
//
// TLSOptions is shared between the REST and gRPC transports, so the env var
// and CLI flag names are prefixed per transport: {REST|GRPC}_TLS_* and
// --{rest|grpc}-tls-* respectively (e.g. CATENA_REST_TLS_CERT_FILE,
// --grpc-tls-key-file).
type TLSOptions struct {
	// Enabled turns on TLS for the transport listener (default false).
	Enabled bool
	// CertFile is the path to the PEM-encoded server certificate.
	// Required when Enabled is true.
	CertFile string
	// KeyFile is the path to the PEM-encoded server private key.
	// Required when Enabled is true.
	KeyFile string
	// ClientCAFile is the path to a PEM-encoded CA bundle used to verify
	// client certificates. Required when MutualAuth is true; ignored otherwise.
	ClientCAFile string
	// MutualAuth requires clients to present a certificate signed by the CA
	// in ClientCAFile (mTLS). Default false.
	MutualAuth bool
}

// RestOptions configures the REST transport.
type RestOptions struct {
	// Port is the TCP port the REST/HTTP server listens on (default 9080).
	Port int `env:"REST_PORT" flag:"rest-port"`
	// TLS configures optional TLS for the REST listener (env: REST_TLS_*).
	TLS TLSOptions
	// CORS is opt-in. Empty AllowedOrigins disables CORS so a gateway/proxy
	// that already injects CORS headers is not doubled.
	AllowedOrigins      []string      `env:"REST_ALLOWED_ORIGINS" flag:"rest-allowed-origins"`
	ExtraAllowedHeaders []string      `env:"REST_EXTRA_ALLOWED_HEADERS" flag:"rest-extra-allowed-headers"`
	ExtraAllowedMethods []string      `env:"REST_EXTRA_ALLOWED_METHODS" flag:"rest-extra-allowed-methods"`
	CorsMaxAge          time.Duration `env:"REST_CORS_MAX_AGE" flag:"rest-cors-max-age"` // Defaults to seconds if no unit is specified
	// Fallback serves HTTP requests that match no ST 2138 route.
	// Assigned in code only; not loaded from the environment or flags.
	// Nil leaves the transport's default 404.
	Fallback http.HandlerFunc `env:"-" flag:"-"`
	// ReadTimeout is the maximum duration for reading the entire request, including the body.
	ReadTimeout time.Duration `env:"REST_READ_TIMEOUT" flag:"rest-read-timeout"`
	// ReadHeaderTimeout is the maximum duration for reading the request headers only.
	ReadHeaderTimeout time.Duration `env:"REST_READ_HEADER_TIMEOUT" flag:"rest-read-header-timeout"`
	// WriteTimeout is the maximum duration before timing out writes of the response. Zero means no timeout.
	WriteTimeout time.Duration `env:"REST_WRITE_TIMEOUT" flag:"rest-write-timeout"`
	// IdleTimeout is the maximum amount of time to wait for the next request when keep-alives are enabled.
	IdleTimeout time.Duration `env:"REST_IDLE_TIMEOUT" flag:"rest-idle-timeout"`
	// MaxHeaderBytes is the maximum number of bytes in the HTTP header.
	MaxHeaderBytes int `env:"REST_MAX_HEADER_BYTES" flag:"rest-max-header-bytes"`
	// MaxBodyBytes is the maximum request body size in bytes.
	// Zero allows no body. Negative disables the limit (unlimited).
	MaxBodyBytes int `env:"REST_MAX_BODY_BYTES" flag:"rest-max-body-bytes"`
	// MaxAssetBodyBytes is the maximum request body size for external-object
	// uploads. Zero allows no body. Negative disables the limit (unlimited).
	MaxAssetBodyBytes int `env:"REST_MAX_ASSET_BODY_BYTES" flag:"rest-max-asset-body-bytes"`
}

// GrpcOptions configures the gRPC transport.
//
// Message size, concurrent-stream, and keepalive fields are passed straight
// through to grpc-go. The grpc-go docs are authoritative for how a value is
// applied, including zero and the library defaults:
// https://pkg.go.dev/google.golang.org/grpc and
// https://pkg.go.dev/google.golang.org/grpc/keepalive.
//
// Negative durations are rejected from the environment and flags.
type GrpcOptions struct {
	// Port is the TCP port the gRPC server listens on (default 6254).
	Port int `env:"GRPC_PORT" flag:"grpc-port"`
	// Reflection enables the gRPC server reflection service, which lets tools
	// like grpcurl discover services at runtime (default false).
	Reflection bool `env:"GRPC_REFLECTION" flag:"grpc-reflection"`
	// DisableHealth turns off the standard gRPC health service (grpc.health.v1).
	// The service is registered by default (default false) so container and
	// orchestrator probes can check the server.
	DisableHealth bool `env:"GRPC_DISABLE_HEALTH" flag:"grpc-disable-health"`
	// TLS configures optional TLS for the gRPC listener (env: GRPC_TLS_*).
	TLS TLSOptions

	// MaxRecvMsgSize is the largest message in bytes the server will accept (default 4 MiB).
	MaxRecvMsgSize int `env:"GRPC_MAX_RECV_MSG_SIZE" flag:"grpc-max-recv-msg-size"`
	// MaxSendMsgSize is the largest message in bytes the server will send (default 4 MiB).
	MaxSendMsgSize int `env:"GRPC_MAX_SEND_MSG_SIZE" flag:"grpc-max-send-msg-size"`
	// MaxConcurrentStreams limits in-flight RPCs on a single client connection (default 100).
	MaxConcurrentStreams uint32 `env:"GRPC_MAX_CONCURRENT_STREAMS" flag:"grpc-max-concurrent-streams"`
	// MaxConnectionIdle closes connections that have had no active RPCs for this duration (default 15m).
	MaxConnectionIdle time.Duration `env:"GRPC_MAX_CONNECTION_IDLE" flag:"grpc-max-connection-idle"`
	// MaxConnectionAge closes connections after this duration regardless of activity (default 0).
	MaxConnectionAge time.Duration `env:"GRPC_MAX_CONNECTION_AGE" flag:"grpc-max-connection-age"`
	// MaxConnectionAgeGrace is how long in-flight RPCs may continue after MaxConnectionAge (default 0).
	MaxConnectionAgeGrace time.Duration `env:"GRPC_MAX_CONNECTION_AGE_GRACE" flag:"grpc-max-connection-age-grace"`
	// KeepaliveTime is how long a connection may be idle before the server pings the client (default 2h).
	KeepaliveTime time.Duration `env:"GRPC_KEEPALIVE_TIME" flag:"grpc-keepalive-time"`
	// KeepaliveTimeout is how long the server waits for a keepalive ping ack before closing the connection (default 20s).
	KeepaliveTimeout time.Duration `env:"GRPC_KEEPALIVE_TIMEOUT" flag:"grpc-keepalive-timeout"`
	// KeepaliveMinTime is the minimum interval a client may send keepalive pings (default 5m).
	KeepaliveMinTime time.Duration `env:"GRPC_KEEPALIVE_MIN_TIME" flag:"grpc-keepalive-min-time"`
	// PermitWithoutStream allows client keepalive pings on connections with no active RPCs (default false).
	PermitWithoutStream bool `env:"GRPC_KEEPALIVE_PERMIT_WITHOUT_STREAM" flag:"grpc-keepalive-permit-without-stream"`
}

type ServerOptions struct {
	// true for development mode, false for production mode
	IsDev bool `env:"DEV_MODE" flag:"dev"`
	// maximum number of concurrent connections (default: 100)
	MaxConnections int `env:"MAX_CONNECTIONS" flag:"max-connections"`
	// AuthzEnabled enables authorization checks for all endpoints. If false, all requests are allowed.
	AuthzEnabled bool `env:"AUTHZ" flag:"authz"`
	// JwtOptions configures JWT validation for incoming requests when AuthzEnabled is true
	JwtOptions JwtValidationOptions
	// Logger is the slog logger the SDK uses. Optional; nil means silent (discard).
	Logger *slog.Logger `env:"-"`
}

// AudienceMatch selects how a token's aud claim is compared with the expected
// audiences in JwtValidationOptions.Audience.
type AudienceMatch = string

const (
	// AudienceMatchAny accepts a token whose aud contains at least one expected audience.
	AudienceMatchAny AudienceMatch = "any"
	// AudienceMatchAll requires a token's aud to contain every expected audience (default).
	AudienceMatchAll AudienceMatch = "all"
)

// JwtValidationOptions controls JWT validation and JWKS discovery.
//
// When authorization is enabled, every access token must include iss, sub, aud,
// exp, nbf, iat, jti, and scope, plus at least one of azp and client_id.
// sid may be omitted; when present it must be a non-empty string. scope must be
// a string and may be empty. jti is checked for presence only, not as a UUID.
// Those presence and type checks always run, regardless of signature validation.
//
// Issuer and Audience are required when authorization is enabled, including when
// InsecureSkipSignatureValidation is set.
type JwtValidationOptions struct {
	// AllowedAlgs specifies which signing algorithms are allowed. If empty, defaults to ES256.
	AllowedAlgs []string
	// Audience lists the expected aud values. At least one is required when
	// authorization is enabled. A token's aud may be a string or an array of strings.
	// AudienceMatch selects whether one or all of these must appear in it.
	Audience []string `env:"JWT_AUDIENCE" flag:"jwt-audience"`
	// AudienceMatch is AudienceMatchAny or AudienceMatchAll (default).
	AudienceMatch AudienceMatch `env:"JWT_AUDIENCE_MATCH" flag:"jwt-audience-match"`
	// Issuer is the expected iss value, and used to discover the JWKS endpoint when
	// signature validation is enabled. Required when authorization is enabled.
	Issuer string `env:"JWT_ISSUER" flag:"jwt-issuer"`
	// Leeway is the clock skew allowed when validating "exp", "nbf", and "iat" claims,
	// and extends a token's effective expiry for streaming connection lifetimes.
	// Zero (the default) grants no extra skew or lifetime. Negative values are ignored.
	Leeway time.Duration `env:"JWT_LEEWAY" flag:"jwt-leeway"`
	// InsecureSkipSignatureValidation disables JWT signature verification only.
	// Claim presence, claim types, the issuer and audience comparison, and the exp,
	// nbf, and iat checks stay on.
	// Zero value (false) means that signatures are being validated, non-zero value (true) means validation is being skipped.
	InsecureSkipSignatureValidation bool `env:"JWT_INSECURE_SKIP_SIGNATURE_VALIDATION" flag:"jwt-insecure-skip-signature-validation"`
	// StartupRetryMaxElapsed bounds JWT JWKS discovery retries during startup. Zero disables retrying and attempts once. Negative values are retried indefinitely.
	StartupRetryMaxElapsedTime time.Duration `env:"JWT_STARTUP_RETRY_MAX_ELAPSED" flag:"jwt-startup-retry-max-elapsed"`
	// Http allows users to provide a custom HTTP client for discovering the JWKS. Optional.
	Http *http.Client
}

// Validate checks that all necessary JWT validation options are set.
// Issuer and at least one Audience are required, with or without signature
// validation. AudienceMatch must be set to either AudienceMatchAny or AudienceMatchAll,
// empty will default to AudienceMatchAll.
func (o JwtValidationOptions) Validate() error {
	var errs []error
	if strings.TrimSpace(o.Issuer) == "" {
		errs = append(errs, errors.New("jwt issuer is required when authorization is enabled: set JwtOptions.Issuer (--jwt-issuer)"))
	}
	if len(o.Audience) == 0 {
		errs = append(errs, errors.New("jwt audience is required when authorization is enabled: set JwtOptions.Audience (--jwt-audience)"))
	} else if slices.ContainsFunc(o.Audience, func(aud string) bool { return strings.TrimSpace(aud) == "" }) {
		errs = append(errs, errors.New("jwt audience must not contain an empty value: check JwtOptions.Audience (--jwt-audience)"))
	}
	switch o.AudienceMatch {
	case "":
		o.AudienceMatch = AudienceMatchAll
	case AudienceMatchAny, AudienceMatchAll:
	default:
		errs = append(errs, fmt.Errorf("jwt audience match %q is not valid (valid: %s, %s)", o.AudienceMatch, AudienceMatchAny, AudienceMatchAll))
	}
	return errors.Join(errs...)
}

// ResolvedAllowedAlgs returns configured signing algorithms, defaulting to ES256 when unset.
func (o JwtValidationOptions) ResolvedAllowedAlgs() []string {
	if len(o.AllowedAlgs) == 0 {
		// Ross Way To Auth specifies ES256, so we default to that
		// but allow users to specify other algorithms if needed.
		return []string{jwt.SigningMethodES256.Alg()}
	}
	return append([]string(nil), o.AllowedAlgs...)
}

// ConnectionProtocol identifies the Catena transport advertised to DashBoard.
type ConnectionProtocol string

const (
	// ProtocolST2138Rest advertises a ST 2138 REST device.
	ProtocolST2138Rest ConnectionProtocol = "st2138-rest"
	// ProtocolST2138Grpc advertises a ST 2138 gRPC device.
	ProtocolST2138Grpc ConnectionProtocol = "st2138-grpc"
	// ProtocolST2138Catena advertises a legacy "catena" device.
	ProtocolST2138Catena ConnectionProtocol = "catena"
)

// DashboardOptions configures the DashBoard connection-props HTTP server that
// advertises this device for the "Detect Frame Information" workflow. It is
// transport-agnostic and can front either a REST or gRPC Catena device.
//
// DashboardOptions must be initialized before use.
// Prefer config.InitOptions or config.DefaultDashboardOptions().
type DashboardOptions struct {
	// ServiceHostname is the address advertised to DashBoard (default "localhost").
	ServiceHostname string `env:"DASHBOARD_SERVICE_HOSTNAME" flag:"dashboard-service-hostname"`
	// Port is the port the connection-props HTTP server listens on (default 8080).
	Port int `env:"DASHBOARD_PORT" flag:"dashboard-port"`
	// ServicePort is the Catena service port advertised to DashBoard (default 6254).
	ServicePort int `env:"DASHBOARD_SERVICE_PORT" flag:"dashboard-service-port"`
	// ServiceTLS controls whether the advertised connection uses TLS/SSL (default false).
	ServiceTLS bool `env:"DASHBOARD_SERVICE_TLS_ENABLED" flag:"dashboard-service-tls-enabled"`
	// Protocol is the transport being advertised (used for logging and the
	// advertised equipmentType).
	Protocol ConnectionProtocol `env:"DASHBOARD_PROTOCOL" flag:"dashboard-protocol"`
	// RefreshInterval is the DashBoard refresh interval in milliseconds (default 30000).
	RefreshInterval uint32
	// NodeName is the optional human-readable node name.
	NodeName string `env:"DASHBOARD_NODE_NAME" flag:"dashboard-node-name"`
	// NodeID is the optional unique node identifier.
	NodeID string `env:"DASHBOARD_NODE_ID" flag:"dashboard-node-id"`
	// ServiceName is the advertised service URL (default "service:catena-device").
	ServiceName string `env:"DASHBOARD_SERVICE_NAME" flag:"dashboard-service-name"`
	// Endpoint is the path served (default "/connect/connection-props.xml").
	Endpoint string `env:"DASHBOARD_ENDPOINT" flag:"dashboard-endpoint"`
	// Logger is the slog logger used by the connection-props server. This server
	// is constructed separately from the regular Catena server, so it does not receive
	// ServerOptions.Logger. Nil means silent (discard).
	Logger *slog.Logger `env:"-"`
}

type LoggerOptions struct {
	// AppName is used in log file naming
	AppName string
	// LogDir is the directory for log files
	LogDir string `env:"LOG_DIR" flag:"log-dir"`
	// Silent suppresses all log output
	Silent bool `env:"SILENT" flag:"silent"`
	// Level is the minimum log level to output
	Level slog.Level `env:"LOG_LEVEL" flag:"log-level"`
	// WriteToFile enables file logging
	WriteToFile bool `env:"LOG_TO_FILE" flag:"log-to-file"`
	// WriteToConsole enables console (stderr) logging
	WriteToConsole bool `env:"LOG_TO_CONSOLE" flag:"log-to-console"`
	// UseJSON outputs logs in JSON format (useful for structured logging)
	UseJSON bool `env:"LOG_USE_JSON" flag:"log-use-json"`
}

func DefaultRuntimeOptions() RuntimeOptions {
	return RuntimeOptions{
		UseGrpc:   false,
		UseRest:   false,
		Rest:      DefaultRestOptions(),
		Grpc:      DefaultGrpcOptions(),
		Server:    DefaultServerOptions(),
		Logger:    DefaultLoggerOptions(),
		Dashboard: DefaultDashboardOptions(),
	}
}

// DefaultDashboardOptions returns sensible defaults for the DashBoard
// connection-props server.
func DefaultDashboardOptions() DashboardOptions {
	return DashboardOptions{
		ServiceHostname: "localhost",
		Port:            8080,
		ServicePort:     6254,
		ServiceTLS:      false,
		Protocol:        ProtocolST2138Grpc,
		RefreshInterval: 30000,
		ServiceName:     "service:catena-device",
		Endpoint:        "/connect/connection-props.xml",
	}
}

func DefaultRestOptions() RestOptions {
	return RestOptions{
		Port:                9080,
		AllowedOrigins:      nil,              // CORS OFF by default (respects gateway/proxy topology)
		ExtraAllowedHeaders: nil,              // required headers already cover the ST 2138 surface
		ExtraAllowedMethods: nil,              // fixed REST method set; extension unlikely
		CorsMaxAge:          10 * time.Minute, // preflight cache; only used once CORS is enabled
		Fallback:            nil,
		ReadTimeout:         15 * time.Second,
		ReadHeaderTimeout:   10 * time.Second,
		WriteTimeout:        0,
		IdleTimeout:         120 * time.Second,
		MaxHeaderBytes:      1 << 20,
		MaxBodyBytes:        1 << 20,
		MaxAssetBodyBytes:   1 << 20,
	}
}

func DefaultGrpcOptions() GrpcOptions {
	return GrpcOptions{
		Port:                  6254,
		Reflection:            false,
		MaxRecvMsgSize:        4 << 20,
		MaxSendMsgSize:        4 << 20,
		MaxConcurrentStreams:  100,
		MaxConnectionIdle:     15 * time.Minute,
		MaxConnectionAge:      0, // avoid severing long-lived connections
		MaxConnectionAgeGrace: 0,
		KeepaliveTime:         2 * time.Hour,
		KeepaliveTimeout:      20 * time.Second,
		KeepaliveMinTime:      5 * time.Minute, // ping-flood guard
		PermitWithoutStream:   false,
	}
}

func DefaultServerOptions() ServerOptions {
	return ServerOptions{
		IsDev:          false,
		MaxConnections: 100,
		AuthzEnabled:   true,
		JwtOptions:     DefaultJwtValidationOptions(),
	}
}

func DefaultJwtValidationOptions() JwtValidationOptions {
	return JwtValidationOptions{
		AllowedAlgs:                     nil, // will default to ES256 in the code if empty
		Audience:                        nil,
		AudienceMatch:                   AudienceMatchAll,
		Issuer:                          "",
		Leeway:                          0,
		InsecureSkipSignatureValidation: false,
		StartupRetryMaxElapsedTime:      45 * time.Second,
		Http:                            nil, // will default to http.DefaultClient in the code if nil
	}
}

// DefaultLoggerOptions returns sensible defaults for release mode
func DefaultLoggerOptions() LoggerOptions {
	return LoggerOptions{
		AppName:        "catena",
		LogDir:         "./logs",
		Silent:         false,
		Level:          slog.LevelInfo, // INFO default in prod
		WriteToFile:    false,
		WriteToConsole: true,
		UseJSON:        false,
	}
}

// make sure all options types implement slog.LogValuer for structured logging of the config
var _ slog.LogValuer = RuntimeOptions{}
var _ slog.LogValuer = RestOptions{}
var _ slog.LogValuer = GrpcOptions{}
var _ slog.LogValuer = TLSOptions{}
var _ slog.LogValuer = ServerOptions{}
var _ slog.LogValuer = JwtValidationOptions{}
var _ slog.LogValuer = LoggerOptions{}
var _ slog.LogValuer = DashboardOptions{}

func (o JwtValidationOptions) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("issuer", o.Issuer),
		slog.String("audience", strings.Join(o.Audience, ",")),
		slog.String("audience_match", o.AudienceMatch),
		slog.Bool("insecure_skip_signature_validation", o.InsecureSkipSignatureValidation),
		slog.Duration("leeway", o.Leeway),
		slog.String("allowed_algs", strings.Join(o.ResolvedAllowedAlgs(), ",")),
	)
}

func (o ServerOptions) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("dev", o.IsDev),
		slog.Int("max_connections", o.MaxConnections),
		slog.Bool("authz_enabled", o.AuthzEnabled),
		slog.Any("jwt_validation", o.JwtOptions),
	)
}

func (o LoggerOptions) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("app_name", o.AppName),
		slog.Bool("silent", o.Silent),
		slog.String("log_dir", o.LogDir),
		slog.String("level", o.Level.String()),
		slog.Bool("write_to_file", o.WriteToFile),
		slog.Bool("write_to_console", o.WriteToConsole),
		slog.Bool("use_json", o.UseJSON),
	)
}

func (o RestOptions) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("port", o.Port),
		slog.Any("tls", o.TLS),
		slog.Any("allowed_origins", o.AllowedOrigins),
		slog.Any("extra_allowed_headers", o.ExtraAllowedHeaders),
		slog.Any("extra_allowed_methods", o.ExtraAllowedMethods),
		slog.Duration("cors_max_age", o.CorsMaxAge),
		slog.Duration("read_timeout", o.ReadTimeout),
		slog.Duration("read_header_timeout", o.ReadHeaderTimeout),
		slog.Duration("write_timeout", o.WriteTimeout),
		slog.Duration("idle_timeout", o.IdleTimeout),
		slog.Int("max_header_bytes", o.MaxHeaderBytes),
		slog.Int("max_body_bytes", o.MaxBodyBytes),
		slog.Int("max_asset_body_bytes", o.MaxAssetBodyBytes),
	)
}

func (o GrpcOptions) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("port", o.Port),
		slog.Bool("reflection", o.Reflection),
		slog.Bool("disable_health", o.DisableHealth),
		slog.Any("tls", o.TLS),
		slog.Int("max_recv_msg_size", o.MaxRecvMsgSize),
		slog.Int("max_send_msg_size", o.MaxSendMsgSize),
		slog.Uint64("max_concurrent_streams", uint64(o.MaxConcurrentStreams)),
		slog.Duration("max_connection_idle", o.MaxConnectionIdle),
		slog.Duration("max_connection_age", o.MaxConnectionAge),
		slog.Duration("max_connection_age_grace", o.MaxConnectionAgeGrace),
		slog.Duration("keepalive_time", o.KeepaliveTime),
		slog.Duration("keepalive_timeout", o.KeepaliveTimeout),
		slog.Duration("keepalive_min_time", o.KeepaliveMinTime),
		slog.Bool("keepalive_permit_without_stream", o.PermitWithoutStream),
	)
}

func (o TLSOptions) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("enabled", o.Enabled),
		slog.String("cert_file", o.CertFile),
		slog.String("key_file", o.KeyFile),
		slog.String("client_ca_file", o.ClientCAFile),
		slog.Bool("mutual_auth", o.MutualAuth),
	)
}

func (o DashboardOptions) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("service_hostname", o.ServiceHostname),
		slog.Int("port", o.Port),
		slog.Int("service_port", o.ServicePort),
		slog.Bool("service_tls", o.ServiceTLS),
		slog.String("protocol", string(o.Protocol)),
		slog.Uint64("refresh_interval", uint64(o.RefreshInterval)),
		slog.String("node_name", o.NodeName),
		slog.String("node_id", o.NodeID),
		slog.String("service_name", o.ServiceName),
		slog.String("endpoint", o.Endpoint),
	)
}

func (o RuntimeOptions) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("use_grpc", o.UseGrpc),
		slog.Bool("use_rest", o.UseRest),
		slog.Any("rest", o.Rest),
		slog.Any("grpc", o.Grpc),
		slog.Any("server", o.Server),
		slog.Any("logger", o.Logger),
		slog.Any("dashboard", o.Dashboard),
	)
}
