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
 * @brief HandlerContext is the context passed to all Catena handlers, providing access to the request context and other information.
 * @file handler_context.go
 * @copyright Copyright © 2026 Ross Video Ltd
 */

package catena

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// TransportContext is the raw, per-request input a transport hands to the
// server: the caller's access token, the request metadata (e.g. headers), and
// the request (or stream) context. The server resolves it - validating the
// token and applying authorization - into the HandlerContext that handlers
// actually receive.
type TransportContext struct {
	AccessToken string
	// Metadata holds the request metadata (e.g. headers). Transports may pass
	// keys in any case: the server lowercases them when it builds the
	// HandlerContext. Keys that differ only in case are merged, with values
	// appended in sorted order of the original keys, so the result is
	// deterministic. A Go map has no order, so transports that care about the
	// order of values across differently-cased keys must merge those keys
	// themselves before building the TransportContext.
	Metadata map[string][]string
	Ctx      context.Context
}

// HandlerContext gives a handler everything it needs to know about the request
// it is serving. Use it to:
//   - check the caller's authorization with the scope helpers
//     (HasReadScope/HasWriteScope/HasAnyReadScope/HasAnyWriteScope). When
//     authorization is disabled these all return true.
//   - read the request Metadata (e.g. headers). Its keys are
//     always lowercase, whatever the transport, so a plain
//     ctx.Metadata["request-start"] works; MetadataValue and MetadataValues
//     accept a key in any case.
//   - read the client's request-start time with RequestStart() and the time the
//     server received the request with RequestReceived(), then compare them to
//     measure transit time (for example, to reject requests that took too long
//     to arrive).
//   - respect cancellation and deadlines through Context() (see below),
//     which matters most for long-running or streaming handlers.
//
// Treat it as read-only; the server fills it in before your handler runs.
type HandlerContext struct {
	Token       *jwt.Token
	readScopes  map[string]struct{}
	writeScopes map[string]struct{}
	// Metadata holds the request metadata (e.g. headers). Keys are always lowercase
	// for every transport (REST, gRPC, or a custom one); the server normalizes them
	// when it builds the context. It is nil when the transport supplied no metadata.
	Metadata     map[string][]string
	authzEnabled bool
	ctx          context.Context
	tokenExpiry  time.Time
	identity     connectionIdentity
	// requestStart is the parsed Request-Start metadata; requestStartPresent is
	// false when the metadata was missing or invalid.
	requestStart        time.Time
	requestStartPresent bool
	// requestReceived is stamped by the server when it builds the context.
	requestReceived time.Time
	// ctxCancel tears down ctx and unregisters its shutdown watcher. The gate
	// builds ctx and stashes cancel here; whoever owns the end of the request
	// (invokeHandler's defer, GetSlots, or a torn-down streaming Connection)
	// calls release(). Do not call this field directly - use release() so the
	// zero HandlerContext (nil cancel) stays safe.
	ctxCancel context.CancelFunc
	log       *slog.Logger
}

// HasReadScope reports whether the caller was granted the named read scope.
// A write grant implies read: holding "foo:w" satisfies HasReadScope("foo") as
// well as HasWriteScope("foo"). It returns true for every scope when
// authorization is disabled.
func (ctx HandlerContext) HasReadScope(scopeName string) bool {
	if !ctx.authzEnabled {
		return true
	}
	_, ok := ctx.readScopes[scopeName]
	return ok
}

// HasWriteScope reports whether the caller was granted the named write scope.
// It returns true for every scope when authorization is disabled.
func (ctx HandlerContext) HasWriteScope(scopeName string) bool {
	if !ctx.authzEnabled {
		return true
	}
	_, ok := ctx.writeScopes[scopeName]
	return ok
}

// AuthzEnabled reports whether the server is enforcing authorization for this
// request. When false, the HasReadScope/HasWriteScope helpers return true for
// every scope regardless of the caller, so handlers that surface per-user,
// token-derived information should branch on this rather than trusting the
// scope helpers.
func (ctx HandlerContext) AuthzEnabled() bool {
	return ctx.authzEnabled
}

// RequireReadScope is the enforcing counterpart to HasReadScope: it returns an
// OK StatusResult when the caller holds the named read scope and a
// PermissionDenied result with a standard message otherwise. Prefer it over
// HasReadScope at authorization gates so call sites don't re-derive the status
// code and message boilerplate.
func (ctx HandlerContext) RequireReadScope(scopeName string) StatusResult {
	if ctx.HasReadScope(scopeName) {
		return StatusWithCode(StatusCodeOk, "")
	}
	return StatusWithCode(StatusCodePermissionDenied, "read scope "+scopeName+" required")
}

// RequireWriteScope is the enforcing counterpart to HasWriteScope: it returns an
// OK StatusResult when the caller holds the named write scope and a
// PermissionDenied result with a standard message otherwise. Prefer it over
// HasWriteScope at authorization gates so call sites don't re-derive the status
// code and message boilerplate.
func (ctx HandlerContext) RequireWriteScope(scopeName string) StatusResult {
	if ctx.HasWriteScope(scopeName) {
		return StatusWithCode(StatusCodeOk, "")
	}
	return StatusWithCode(StatusCodePermissionDenied, "write scope "+scopeName+" required")
}

// HasAnyWriteScope reports whether the caller holds at least one write scope,
// i.e. whether they are allowed to make any change at all. Use it as a coarse
// gate before the more specific HasWriteScope check.
func (ctx HandlerContext) HasAnyWriteScope() bool {
	return slices.ContainsFunc(catenaScopes, ctx.HasWriteScope)
}

// HasAnyReadScope reports whether the caller holds at least one read scope,
// i.e. whether they are allowed to read anything at all. Use it as a coarse
// gate before the more specific HasReadScope check.
func (ctx HandlerContext) HasAnyReadScope() bool {
	return slices.ContainsFunc(catenaScopes, ctx.HasReadScope)
}

// MetadataValues returns all values of the named metadata key, in the order
// they were received, or nil when the key is absent. The key is matched
// case-insensitively, so MetadataValues("Request-Start") finds the same values
// on every transport. Custom transports with differently-cased keys must merge
// them themselves before building the HandlerContext, if they want to guarantee
// arrival order.
func (ctx HandlerContext) MetadataValues(key string) []string {
	return ctx.Metadata[strings.ToLower(key)]
}

// MetadataValue returns the first value of the named metadata key. The key is
// matched case-insensitively. ok is false when the key is absent or has no
// values.
func (ctx HandlerContext) MetadataValue(key string) (value string, ok bool) {
	values := ctx.MetadataValues(key)
	if len(values) == 0 {
		return "", false
	}
	return values[0], true
}

// normalizeMetadata returns a copy of md with every key lowercased and every
// value slice copied, so the result shares nothing with the transport's map.
// nil stays nil. Keys that differ only in case are merged; the original keys
// are visited in sorted order so the merged value order is deterministic.
func normalizeMetadata(md map[string][]string) map[string][]string {
	if md == nil {
		return nil
	}
	normalized := make(map[string][]string, len(md))
	for _, key := range slices.Sorted(maps.Keys(md)) {
		lower := strings.ToLower(key)
		normalized[lower] = append(normalized[lower], md[key]...)
	}
	return normalized
}

// requestStartKey is the metadata key carrying the time the client sent the request
const requestStartKey = "request-start"

// RequestStart returns the time the client sent the request, parsed from the
// Request-Start metadata (milliseconds since the Unix epoch). present is false
// when the metadata was missing or invalid, in which case start is the zero time;
// an invalid value never causes the request to be rejected.
func (ctx HandlerContext) RequestStart() (start time.Time, present bool) {
	return ctx.requestStart, ctx.requestStartPresent
}

// RequestReceived returns the time the server received the request. It is set
// by the server (the client does not send it) before any token validation. It is
// always set for contexts built by the server.
func (ctx HandlerContext) RequestReceived() time.Time {
	return ctx.requestReceived
}

// Context returns the context.Context for this request. It is Done when either
// the request (or stream) ends or the server begins shutting down, whichever
// happens first, and it carries any deadline and values from the request.
// Long-running and streaming handlers should select on ctx.Done() (or pass ctx
// to cancellable calls) so they stop promptly when the caller goes away or the
// server is stopping.
func (ctx HandlerContext) Context() context.Context {
	return ctx.ctx
}

// release cancels the request context and unregisters its shutdown watcher. It
// is safe to call multiple times and on a zero HandlerContext (nil ctxCancel),
// so callers can defer it unconditionally after the gate.
func (ctx HandlerContext) release() {
	if ctx.ctxCancel != nil {
		ctx.ctxCancel()
	}
}

// Logger returns a copy of the injected server logger, tagged
// with "component" and "endpoint".
// If the logger is not set, it returns a discard logger.
func (ctx HandlerContext) Logger() *slog.Logger {
	if ctx.log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return ctx.log
}

// setLogger sets the logger for this request, tagged with the handler component
// and the endpoint being served. A nil logger discards records.
// Intended for use by the server when building the HandlerContext.
func (ctx *HandlerContext) setLogger(log *slog.Logger, endpoint EndpointType) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	ctx.log = log.With("component", "handler", "endpoint", endpoint.String())
}
