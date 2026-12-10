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
 * @brief load configuration for the Catena SDK.
 * @file load.go
 * @copyright Copyright © 2026 Ross Video Ltd
 * @author Andrew Brown (andrew.brown@rossvideo.com)
 * @date 2026-05-29
 */

package config

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

var ErrHelp = flag.ErrHelp

type InitOption func(opts *initOptions)

type initOptions struct {
	prefix           string
	defaults         RuntimeOptions
	suppressedInputs []string
	onlyInputs       []string
	onlyInputsSet    bool
}

func WithPrefix(prefix string) InitOption {
	return func(opts *initOptions) {
		opts.prefix = prefix
	}
}

func WithDefaults(defaults RuntimeOptions) InitOption {
	return func(opts *initOptions) {
		opts.defaults = defaults
	}
}

func WithSuppressedInputs(inputs ...string) InitOption {
	return func(opts *initOptions) {
		opts.suppressedInputs = inputs
	}
}

// WithOnlyInputs is the allowlist counterpart of WithSuppressedInputs: only the
// named inputs are loaded from env and CLI, and every other input is suppressed.
// New config options are therefore hidden by default, with no list to maintain.
//
// Names are matched by CLI flag name and may use path.Match wildcards, for
// example "grpc-tls-*". A name listed in both WithOnlyInputs and
// WithSuppressedInputs is suppressed. Calling WithOnlyInputs with no names
// suppresses everything.
func WithOnlyInputs(inputs ...string) InitOption {
	return func(opts *initOptions) {
		opts.onlyInputs = inputs
		opts.onlyInputsSet = true
	}
}

// InitOptions builds RuntimeOptions from defaults, environment variables,
// and command-line flags.
//
// Value precedence is:
// 1. defaults (DefaultRuntimeOptions, or WithDefaults if provided)
// 2. environment variables
// 3. command-line flags
//
// By default, environment variable names use the CATENA prefix, such as
// CATENA_LOG_LEVEL. WithPrefix changes this prefix.
//
// appName is used as the flag set name, appears in help output, is assigned to
// Logger.AppName, and may be used for log file naming. args should contain the
// command-line arguments to parse, excluding argv[0].
//
// Optional InitOption values customize loading behavior:
//   - WithPrefix("MYAPP") uses MYAPP_* environment variable names.
//   - WithDefaults(opts) replaces the default base RuntimeOptions before env/flag overrides.
//   - WithSuppressedInputs(names...) suppresses both env and CLI loading for the
//     provided option names (matched by CLI flag name, e.g. "dashboard-node-id").
//     Suppressed options are not registered in flag help output and their env vars
//     are ignored.
//   - WithOnlyInputs(names...) is the allowlist form: only the provided option
//     names (wildcards like "grpc-tls-*" allowed) are loaded and all others are
//     suppressed. Suppressed names still win over allowed ones.
//
// If the help flag is provided, InitOptions prints usage and returns ErrHelp.
// If an environment variable or command-line flag cannot be parsed, it prints
// the error, prints usage, and returns the parse error. Callers should generally
// handle any non-nil error by choosing an exit code rather than printing the
// error again.
func InitOptions(appName string, args []string, initOpts ...InitOption) (RuntimeOptions, error) {
	// default init options before applying any custom options
	resolvedInitOpts := &initOptions{
		// default prefix is CATENA but can be overridden by init options
		prefix: "CATENA",
		// start off with the default runtime options, users may inject custom defaults via init options which will override these
		defaults: DefaultRuntimeOptions(),
	}

	// apply any custom init options to override defaults like the env var prefix or default option values
	for _, opt := range initOpts {
		opt(resolvedInitOpts)
	}

	// start with defaults and then override them with env vars and cli flags
	// cli flags take precedence over env vars
	opts := resolvedInitOpts.defaults
	// manually inject the app name into the Logger options
	opts.Logger.AppName = appName

	// Continue on err so we can send the err back to caller and letting them
	// handle exiting if they want to
	flags := flag.NewFlagSet(appName, flag.ContinueOnError)
	loader := &configLoader{
		flags:            flags,
		envPrefix:        resolvedInitOpts.prefix + "_",
		suppressedInputs: resolvedInitOpts.suppressedInputs,
		onlyInputs:       resolvedInitOpts.onlyInputs,
		onlyInputsSet:    resolvedInitOpts.onlyInputsSet,
	}
	// chain building all the options up
	loader.
		// runtime options
		extractBool("USE_GRPC", "use-grpc", "Enable gRPC transport", &opts.UseGrpc).
		extractBool("USE_REST", "use-rest", "Enable REST transport", &opts.UseRest).
		// transport options
		extractInt("REST_PORT", "rest-port", "Port the REST transport listens on", &opts.Rest.Port).
		extractBool("REST_TLS_ENABLED", "rest-tls-enabled", "Enable TLS on the REST transport listener", &opts.Rest.TLS.Enabled).
		extractString("REST_TLS_CERT_FILE", "rest-tls-cert-file", "Path to the PEM server certificate for the REST transport", &opts.Rest.TLS.CertFile).
		extractString("REST_TLS_KEY_FILE", "rest-tls-key-file", "Path to the PEM server private key for the REST transport", &opts.Rest.TLS.KeyFile).
		extractString("REST_TLS_CLIENT_CA_FILE", "rest-tls-client-ca-file", "Path to the PEM client CA bundle for REST mutual TLS", &opts.Rest.TLS.ClientCAFile).
		extractBool("REST_TLS_MUTUAL_AUTH", "rest-tls-mutual-auth", "Require and verify client certificates on the REST transport (mTLS)", &opts.Rest.TLS.MutualAuth).
		extractStringSlice("REST_ALLOWED_ORIGINS", "rest-allowed-origins", "Comma-separated CORS allowed origins (* for any). Empty disables CORS", &opts.Rest.AllowedOrigins).
		extractStringSlice("REST_EXTRA_ALLOWED_HEADERS", "rest-extra-allowed-headers", "Additional CORS allowed headers (unioned with SDK baselines)", &opts.Rest.ExtraAllowedHeaders).
		extractStringSlice("REST_EXTRA_ALLOWED_METHODS", "rest-extra-allowed-methods", "Additional CORS allowed methods (unioned with SDK baselines)", &opts.Rest.ExtraAllowedMethods).
		extractPositiveDuration("REST_CORS_MAX_AGE", "rest-cors-max-age", "CORS preflight Max-Age duration (e.g. 10m, 600s). Defaults to seconds if no unit is specified.", &opts.Rest.CorsMaxAge).
		extractPositiveDuration("REST_READ_TIMEOUT", "rest-read-timeout", "Maximum duration for reading the entire request, including the body. Zero means no timeout. Defaults to seconds if no unit is specified.", &opts.Rest.ReadTimeout).
		extractPositiveDuration("REST_READ_HEADER_TIMEOUT", "rest-read-header-timeout", "Maximum duration for reading request headers. Zero falls back to the read timeout. Defaults to seconds if no unit is specified.", &opts.Rest.ReadHeaderTimeout).
		extractPositiveDuration("REST_WRITE_TIMEOUT", "rest-write-timeout", "Maximum duration before timing out response writes. Zero means no timeout. Defaults to seconds if no unit is specified.", &opts.Rest.WriteTimeout).
		extractPositiveDuration("REST_IDLE_TIMEOUT", "rest-idle-timeout", "Maximum time to wait for the next request on keep-alive connections. Zero falls back to the read timeout. Defaults to seconds if no unit is specified.", &opts.Rest.IdleTimeout).
		extractInt("REST_MAX_HEADER_BYTES", "rest-max-header-bytes", "Maximum size of request headers in bytes. Zero or negative uses the net/http default (1 MiB)", &opts.Rest.MaxHeaderBytes).
		extractInt("REST_MAX_BODY_BYTES", "rest-max-body-bytes", "Maximum request body size in bytes. Zero allows no body. Negative disables the limit", &opts.Rest.MaxBodyBytes).
		extractInt("REST_MAX_ASSET_BODY_BYTES", "rest-max-asset-body-bytes", "Maximum asset upload body size in bytes. Zero allows no body. Negative disables the limit", &opts.Rest.MaxAssetBodyBytes).
		extractInt("GRPC_PORT", "grpc-port", "Port the gRPC transport listens on", &opts.Grpc.Port).
		extractBool("GRPC_REFLECTION", "grpc-reflection", "Enable gRPC server reflection", &opts.Grpc.Reflection).
		extractBool("GRPC_DISABLE_HEALTH", "grpc-disable-health", "Disable the standard gRPC health service (grpc.health.v1), which is otherwise enabled", &opts.Grpc.DisableHealth).
		extractBool("GRPC_TLS_ENABLED", "grpc-tls-enabled", "Enable TLS on the gRPC transport listener", &opts.Grpc.TLS.Enabled).
		extractString("GRPC_TLS_CERT_FILE", "grpc-tls-cert-file", "Path to the PEM server certificate for the gRPC transport", &opts.Grpc.TLS.CertFile).
		extractString("GRPC_TLS_KEY_FILE", "grpc-tls-key-file", "Path to the PEM server private key for the gRPC transport", &opts.Grpc.TLS.KeyFile).
		extractString("GRPC_TLS_CLIENT_CA_FILE", "grpc-tls-client-ca-file", "Path to the PEM client CA bundle for gRPC mutual TLS", &opts.Grpc.TLS.ClientCAFile).
		extractBool("GRPC_TLS_MUTUAL_AUTH", "grpc-tls-mutual-auth", "Require and verify client certificates on the gRPC transport (mTLS)", &opts.Grpc.TLS.MutualAuth).
		extractPositiveInt("GRPC_MAX_RECV_MSG_SIZE", "grpc-max-recv-msg-size", "Maximum gRPC message size in bytes the server accepts", &opts.Grpc.MaxRecvMsgSize).
		extractPositiveInt("GRPC_MAX_SEND_MSG_SIZE", "grpc-max-send-msg-size", "Maximum gRPC message size in bytes the server sends", &opts.Grpc.MaxSendMsgSize).
		extractUint32("GRPC_MAX_CONCURRENT_STREAMS", "grpc-max-concurrent-streams", "Maximum in-flight gRPC RPCs per connection", &opts.Grpc.MaxConcurrentStreams).
		extractPositiveDuration("GRPC_MAX_CONNECTION_IDLE", "grpc-max-connection-idle", "Close gRPC connections with no active RPCs after this duration", &opts.Grpc.MaxConnectionIdle).
		extractPositiveDuration("GRPC_MAX_CONNECTION_AGE", "grpc-max-connection-age", "Close gRPC connections after this duration regardless of activity", &opts.Grpc.MaxConnectionAge).
		extractPositiveDuration("GRPC_MAX_CONNECTION_AGE_GRACE", "grpc-max-connection-age-grace", "How long in-flight gRPC RPCs may continue after max connection age", &opts.Grpc.MaxConnectionAgeGrace).
		extractPositiveDuration("GRPC_KEEPALIVE_TIME", "grpc-keepalive-time", "How long a gRPC connection may be idle before the server pings the client", &opts.Grpc.KeepaliveTime).
		extractPositiveDuration("GRPC_KEEPALIVE_TIMEOUT", "grpc-keepalive-timeout", "How long the gRPC server waits for a keepalive ping ack before closing the connection", &opts.Grpc.KeepaliveTimeout).
		extractPositiveDuration("GRPC_KEEPALIVE_MIN_TIME", "grpc-keepalive-min-time", "Minimum interval allowed between client gRPC keepalive pings", &opts.Grpc.KeepaliveMinTime).
		extractBool("GRPC_KEEPALIVE_PERMIT_WITHOUT_STREAM", "grpc-keepalive-permit-without-stream", "Allow client gRPC keepalive pings when there are no active RPCs", &opts.Grpc.PermitWithoutStream).
		//server options
		extractInt("MAX_CONNECTIONS", "max-connections", "Maximum number of Connect and REST SSE subscriptions", &opts.Server.MaxConnections).
		extractBool("DEV_MODE", "dev", "Enable development mode", &opts.Server.IsDev).
		extractBool("AUTHZ", "authz", "Enable authorization checks (requires auth). Use --authz=false to disable", &opts.Server.AuthzEnabled).
		// JWT validation options
		extractString("JWT_ISSUER", "jwt-issuer", "Expected JWT issuer for validating incoming requests", &opts.Server.JwtOptions.Issuer).
		extractStringSlice("JWT_AUDIENCE", "jwt-audience", "Comma-separated expected JWT audiences for validating incoming requests", &opts.Server.JwtOptions.Audience).
		extractString("JWT_AUDIENCE_MATCH", "jwt-audience-match", "Whether a token's aud must contain any or all of the expected audiences (any, all)", &opts.Server.JwtOptions.AudienceMatch).
		extractDuration("JWT_LEEWAY", "jwt-leeway", "Clock-skew tolerance for JWT exp, nbf, and iat claims, also added to a token's exp for connection expiry", &opts.Server.JwtOptions.Leeway).
		extractBool("JWT_INSECURE_SKIP_SIGNATURE_VALIDATION", "jwt-insecure-skip-signature-validation", "Whether to skip signature validation and validate claims only (insecure).", &opts.Server.JwtOptions.InsecureSkipSignatureValidation).
		extractDuration("JWT_STARTUP_RETRY_MAX_ELAPSED", "jwt-startup-retry-max-elapsed", "Maximum elapsed time for retrying JWT JWKS discovery during startup", &opts.Server.JwtOptions.StartupRetryMaxElapsedTime).
		// DashBoard connection-props options
		extractString("DASHBOARD_SERVICE_HOSTNAME", "dashboard-service-hostname", "Advertised hostname/address for DashBoard connection props", &opts.Dashboard.ServiceHostname).
		extractInt("DASHBOARD_PORT", "dashboard-port", "Port for the DashBoard connection-props HTTP server", &opts.Dashboard.Port).
		extractInt("DASHBOARD_SERVICE_PORT", "dashboard-service-port", "Catena service port advertised to DashBoard", &opts.Dashboard.ServicePort).
		extractBool("DASHBOARD_SERVICE_TLS_ENABLED", "dashboard-service-tls-enabled", "Whether the advertised DashBoard connection uses TLS", &opts.Dashboard.ServiceTLS).
		extractConnectionProtocol("DASHBOARD_PROTOCOL", "dashboard-protocol", "Transport advertised to DashBoard (st2138-rest, st2138-grpc, catena)", &opts.Dashboard.Protocol).
		extractString("DASHBOARD_SERVICE_NAME", "dashboard-service-name", "Advertised service URL for DashBoard connection props", &opts.Dashboard.ServiceName).
		extractString("DASHBOARD_NODE_NAME", "dashboard-node-name", "Human-readable node name advertised to DashBoard", &opts.Dashboard.NodeName).
		extractString("DASHBOARD_NODE_ID", "dashboard-node-id", "Unique node identifier advertised to DashBoard", &opts.Dashboard.NodeID).
		extractString("DASHBOARD_ENDPOINT", "dashboard-endpoint", "Path served by the DashBoard connection-props HTTP server", &opts.Dashboard.Endpoint).
		// logging options
		extractBool("SILENT", "silent", "Suppress all log output", &opts.Logger.Silent).
		extractString("LOG_DIR", "log-dir", "Directory for log files", &opts.Logger.LogDir).
		extractLogLevel("LOG_LEVEL", "log-level", "Minimum log level to output", &opts.Logger.Level).
		extractBool("LOG_TO_FILE", "log-to-file", "Enable file logging", &opts.Logger.WriteToFile).
		extractBool("LOG_TO_CONSOLE", "log-to-console", "Enable console logging", &opts.Logger.WriteToConsole).
		extractBool("LOG_USE_JSON", "log-use-json", "Output logs in JSON format", &opts.Logger.UseJSON)

	// basic flag lib doesn't support repeating flags, so we can just manually do the 3
	// levels of verbosity as a special case that sets the log level
	// they are shorthands for log-level, so they follow its suppression
	flagWarn, flagInfo, flagDebug := new(bool), new(bool), new(bool)
	if !loader.shouldSuppressInput("log-level") {
		flags.BoolVar(flagWarn, "v", false, "Warning logging level (equivalent to log level WARN)")
		flags.BoolVar(flagInfo, "vv", false, "Info logging level (equivalent to log level INFO)")
		flags.BoolVar(flagDebug, "vvv", false, "Debug logging level (equivalent to log level DEBUG)")
	}

	// if there was an error setting up the flags (e.g. invalid env var) return that
	if loader.err != nil {
		fmt.Fprintf(flags.Output(), "Error parsing configuration: %v\n\n", loader.err)
		flags.Usage()
		return RuntimeOptions{}, loader.err
	}

	// do the cli parse now so it overrides any env vars
	err := flags.Parse(args)
	if err != nil {
		return RuntimeOptions{}, err
	}

	// check if log level was set via the log-level flag
	setLogLevel := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "log-level" {
			setLogLevel = true
		}
	})
	// if log level flag wasn't set, check the shorthand verbosity flags
	if !setLogLevel {
		if *flagWarn {
			opts.Logger.Level = slog.LevelWarn
		}
		if *flagInfo {
			opts.Logger.Level = slog.LevelInfo
		}
		if *flagDebug {
			opts.Logger.Level = slog.LevelDebug
		}
	}

	// done, return the filled options
	return opts, nil
}

type configLoader struct {
	err              error
	flags            *flag.FlagSet
	envPrefix        string
	suppressedInputs []string
	onlyInputs       []string
	onlyInputsSet    bool
}

func (l *configLoader) prefixEnv(name string) string {
	return l.envPrefix + name
}

func (l *configLoader) shouldSuppressInput(cliName string) bool {
	if slices.Contains(l.suppressedInputs, cliName) {
		return true
	}
	if !l.onlyInputsSet {
		return false
	}
	return !slices.ContainsFunc(l.onlyInputs, func(pattern string) bool {
		// a malformed pattern returns an error and simply doesn't match
		ok, _ := path.Match(pattern, cliName)
		return ok
	})
}

func (l *configLoader) extractBool(envName, cliName, usage string, val *bool) *configLoader {
	// skip if suppressed, this allows user code to customize which options are exposed via cli and env.
	if l.shouldSuppressInput(cliName) {
		return l
	}
	envName = l.prefixEnv(envName)
	// we have to do custom parsing for bools since strconv.ParseBool is very strict and
	// doesn't handle common env var values like "1" or "yes" also the flag package's
	// BoolVar doesn't support custom parsing, so we have to do it manually here instead
	// of using loadParser
	l.flags.BoolVar(val, cliName, *val, usage+" (env: "+envName+")")
	if l.err != nil {
		return l
	}
	if v := os.Getenv(envName); v != "" {
		switch strings.ToLower(v) {
		case "true", "1", "yes", "on":
			*val = true
		case "false", "0", "no", "off":
			*val = false
		default:
			l.err = fmt.Errorf("%s is not a valid bool for %s", v, envName)
		}
	}
	return l
}

func (l *configLoader) extractInt(envName, cliName, usage string, val *int) *configLoader {
	// just wrap strconv.Atoi, works cause the signature is the same
	loadParser(l, envName, cliName, usage, val, strconv.Atoi)
	return l
}

func (l *configLoader) extractPositiveInt(envName, cliName, usage string, val *int) *configLoader {
	loadParser(l, envName, cliName, usage, val, parsePositiveInt)
	return l
}

func (l *configLoader) extractUint32(envName, cliName, usage string, val *uint32) *configLoader {
	loadParser(l, envName, cliName, usage, val, parseUint32)
	return l
}

func (l *configLoader) extractString(envName, cliName, usage string, val *string) *configLoader {
	// dummy passthrough parser func
	loadParser(l, envName, cliName, usage, val, func(s string) (string, error) {
		return s, nil
	})
	return l
}

func (l *configLoader) extractStringSlice(envName, cliName, usage string, val *[]string) *configLoader {
	loadParser(l, envName, cliName, usage, val, parseStringSlice)
	return l
}

func (l *configLoader) extractDuration(envName, cliName, usage string, val *time.Duration) *configLoader {
	loadParser(l, envName, cliName, usage, val, parseDuration)
	return l
}

func (l *configLoader) extractPositiveDuration(envName, cliName, usage string, val *time.Duration) *configLoader {
	loadParser(l, envName, cliName, usage, val, parsePositiveDuration)
	return l
}

// parsePositiveInt parses an int that must be greater than or equal to zero.
func parsePositiveInt(s string) (int, error) {
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, err
	}

	if v < 0 {
		return 0, fmt.Errorf("%s is not a valid positive integer", s)
	}
	return v, nil
}

func parseUint32(s string) (uint32, error) {
	v, err := strconv.ParseUint(strings.TrimSpace(s), 10, 32)
	if err != nil {
		return 0, err
	}
	return uint32(v), nil
}

// parseStringSlice comma-splits, trims, and drops empty tokens so "" and
// whitespace-only values collapse to nil (CORS off for allowed origins).
func parseStringSlice(s string) ([]string, error) {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// parseDuration parses a duration string like "10m", "600s", "1h30m", etc.
// Defaults to seconds if no unit is specified.
func parseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if d, err := time.ParseDuration(s); err == nil {
		return d, nil
	}
	if _, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.ParseDuration(s + "s")
	}
	return 0, fmt.Errorf("%s is not a valid duration", s)
}

// parseDuration but only returns a duration if it is non-negative
// otherwise it errors.
func parsePositiveDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "-") {
		return 0, fmt.Errorf("%s is not a valid positive duration", s)
	}
	return parseDuration(s)
}

func (l *configLoader) extractConnectionProtocol(envName, cliName, usage string, val *ConnectionProtocol) *configLoader {
	// custom parser that validates the protocol against the known values
	loadParser(l, envName, cliName, usage, val, func(s string) (ConnectionProtocol, error) {
		switch ConnectionProtocol(s) {
		case ProtocolST2138Rest, ProtocolST2138Grpc, ProtocolST2138Catena:
			return ConnectionProtocol(s), nil
		default:
			return "", fmt.Errorf("%q is not a valid protocol (valid: %s, %s, %s)", s,
				ProtocolST2138Rest, ProtocolST2138Grpc, ProtocolST2138Catena)
		}
	})
	return l
}

func (l *configLoader) extractLogLevel(envName, cliName, usage string, val *slog.Level) *configLoader {
	// custom parser to convert from string to slog.Level
	loadParser(l, envName, cliName, usage, val, func(s string) (slog.Level, error) {
		var level slog.Level
		err := level.UnmarshalText([]byte(s))
		return level, err
	})
	return l
}

// loadParser is a helper that abstracts the common pattern of loading a config value from
// env and cli with error handling. It takes configLoader as a parameter instead of
// being a method because generic methods on non-generic types are not supported in Go.
func loadParser[T any](l *configLoader, envName, cliName, usage string, val *T, parser func(string) (T, error)) {
	// skip if suppressed, this allows user code to customize which options are exposed via cli and env.
	if l.shouldSuppressInput(cliName) {
		return
	}

	envName = l.prefixEnv(envName)

	// always register the flag so it appears in help
	l.flags.Var(newParserValue(val, parser), cliName, usage+" (env: "+envName+")")
	// if there's an error skip env parsing. just pass over this so it
	// cascades down to the end of the options parsing and the usage will show everything
	if l.err != nil {
		return
	}
	// parse the env var now, cli will overwrite during flags.Parse if set
	if v := os.Getenv(envName); v != "" {
		parsed, err := parser(v)
		if err != nil {
			l.err = err
			return
		}
		*val = parsed
	}
}

// compile-time check that parserValue implements flag.Value
var _ flag.Value = (*parserValue[any])(nil)

type parserValue[T any] struct {
	val    *T
	parser func(string) (T, error)
}

func newParserValue[T any](val *T, parser func(string) (T, error)) *parserValue[T] {
	return &parserValue[T]{val: val, parser: parser}
}

func (p *parserValue[T]) String() string {
	if p.val == nil {
		return ""
	}
	return fmt.Sprintf("%v", *p.val)
}

func (p *parserValue[T]) Set(s string) error {
	parsed, err := p.parser(s)
	if err != nil {
		return err
	}
	*p.val = parsed
	return nil
}
