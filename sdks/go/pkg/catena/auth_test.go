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
 * @brief Unit tests for auth.go
 * @file auth_test.go
 * @copyright Copyright © 2026 Ross Video Ltd
 * @author Andrew Brown (andrew.brown@rossvideo.com)
 * @date 2026-05-22
 */

package catena

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cenkalti/backoff/v5"
	"github.com/golang-jwt/jwt/v5"

	"github.com/rossvideo/catena/sdks/go/pkg/st2138"
)

func TestNewJwtValidator(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		var server *httptest.Server
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/.well-known/openid-configuration":
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"jwks_uri":"%s/keys"}`, server.URL)
			case "/keys":
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"keys": []}`)
			default:
				t.Fatalf("unexpected path: %s", r.URL.Path)
			}
		}))
		defer server.Close()

		validator, err := newJwtValidator(t.Context(), nil, JwtValidationOptions{
			Issuer:                     server.URL,
			Http:                       server.Client(),
			StartupRetryMaxElapsedTime: 0, //single attempt
		})
		if err != nil {
			t.Fatalf("newJwtValidator() error = %v", err)
		}
		if validator == nil {
			t.Fatal("newJwtValidator() got nil, want non-nil")
		}
	})

	t.Run("empty http", func(t *testing.T) {
		validator, err := newJwtValidator(t.Context(), nil, JwtValidationOptions{
			InsecureSkipSignatureValidation: true,
			StartupRetryMaxElapsedTime:      0, //single attempt
		})
		if err != nil {
			t.Fatalf("newJwtValidator() error = %v", err)
		}
		if validator == nil {
			t.Fatal("newJwtValidator() got nil, want non-nil")
		}
		validatorTyped, ok := validator.(*jwtValidator)
		if !ok {
			t.Fatalf("newJwtValidator() got type %T, want *jwtValidator", validator)
		}
		if validatorTyped.options.Http != http.DefaultClient {
			t.Fatalf("newJwtValidator() got Http = %v, want %v", validatorTyped.options.Http, http.DefaultClient)
		}
	})

	t.Run("insecure signature validation warning", func(t *testing.T) {
		var logBuf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&logBuf, nil))
		_, err := newJwtValidator(t.Context(), log, JwtValidationOptions{
			InsecureSkipSignatureValidation: true,
			StartupRetryMaxElapsedTime:      0, //single attempt
		})
		if err != nil {
			t.Fatalf("newJwtValidator() error = %v", err)
		}
		logOutput := logBuf.String()
		if !strings.Contains(logOutput, "level=WARN") || !strings.Contains(logOutput, "signature validation disabled") {
			t.Fatalf("newJwtValidator() did not log signature validation disabled warning, got: %q", logOutput)
		}
	})

	t.Run("logger with component tag", func(t *testing.T) {
		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, nil))
		validator, err := newJwtValidator(t.Context(), log, JwtValidationOptions{
			InsecureSkipSignatureValidation: true,
			StartupRetryMaxElapsedTime:      0, //single attempt
		})
		if err != nil {
			t.Fatalf("newJwtValidator() error = %v", err)
		}
		validatorTyped, ok := validator.(*jwtValidator)
		if !ok {
			t.Fatalf("newJwtValidator() got type %T, want *jwtValidator", validator)
		}
		validatorTyped.log.Info("probe")
		if !strings.Contains(buf.String(), "component=jwt") {
			t.Fatalf("newJwtValidator() log output = %q, want component=jwt", buf.String())
		}
	})

	t.Run("discoverJWKSEndpoint error", func(t *testing.T) {
		_, err := newJwtValidator(t.Context(), nil, JwtValidationOptions{
			Issuer:                     "http://[::1",
			Http:                       http.DefaultClient,
			StartupRetryMaxElapsedTime: 0, //single attempt
		})
		if err == nil || !strings.Contains(err.Error(), "discover jwks endpoint") {
			t.Fatalf("newJwtValidator() error = %v, want discover jwks endpoint", err)
		}
	})

	t.Run("create keyfunc error", func(t *testing.T) {
		var server *httptest.Server
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/.well-known/openid-configuration" {
				t.Fatalf("unexpected path: %s", r.URL.Path)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			// return a bad url so keyfunc creation fails
			_, _ = fmt.Fprintf(w, `{"jwks_uri":"http://[::1/keys"}`)
		}))
		defer server.Close()
		_, err := newJwtValidator(t.Context(), nil, JwtValidationOptions{
			Issuer:                     server.URL,
			Http:                       server.Client(),
			StartupRetryMaxElapsedTime: 0, //single attempt
		})
		if err == nil || !strings.Contains(err.Error(), "create keyfunc") {
			t.Fatalf("newJwtValidator() error = %v, want create keyfunc", err)
		}
	})

	t.Run("nil context is permanent", func(t *testing.T) {

		var server *httptest.Server
		var discoveryAttempts atomic.Int32
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/.well-known/openid-configuration" {
				discoveryAttempts.Add(1)
				http.Error(w, "error", http.StatusInternalServerError)
			}
		}))
		defer server.Close()

		var nilCxt context.Context
		_, err := newJwtValidator(nilCxt, nil, JwtValidationOptions{
			Issuer:                     server.URL,
			Http:                       http.DefaultClient,
			StartupRetryMaxElapsedTime: -1, // indefinite retry
		})

		if err == nil {
			t.Fatalf("expected an error")
		}

		if !strings.Contains(err.Error(), "nil context provided") {
			t.Fatalf("unexpected error: %v, want nil context provided", err)
		}

		if numberOfAttempts := discoveryAttempts.Load(); numberOfAttempts >= 1 {
			t.Fatalf("discovery attempts = %d, want 0", numberOfAttempts)
		}

	})
}

func TestNewJwtValidator_Retry(t *testing.T) {

	t.Run("successful retries", func(t *testing.T) {
		t.Parallel()

		var server *httptest.Server
		var discoveryAttempts atomic.Int32
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/.well-known/openid-configuration" {
				attempt := discoveryAttempts.Add(1)

				if attempt <= 2 {
					http.Error(w, "Error code", http.StatusInternalServerError)
					return
				}

				_, _ = fmt.Fprintf(w, `{"jwks_uri":"%s/keys"}`, server.URL)
				return
			}
			if r.URL.Path == "/keys" {
				_, _ = fmt.Fprint(w, `{"keys":[]}`)
				return
			}
			http.NotFound(w, r)
		}))
		defer server.Close()

		_, err := newJwtValidator(t.Context(), nil, JwtValidationOptions{
			Issuer:                     server.URL,
			Http:                       server.Client(),
			StartupRetryMaxElapsedTime: 3 * time.Second,
		})

		if err != nil {
			t.Fatalf("newJwtValidator() error = %v", err)
		}

		if numberOfAttempts := discoveryAttempts.Load(); numberOfAttempts != 3 {
			t.Fatalf("discovery attempts = %d, want 3", numberOfAttempts)
		}
	})

	t.Run("retry budget exceeded", func(t *testing.T) {

		t.Parallel()

		var server *httptest.Server
		var discoveryAttempts atomic.Int32
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/.well-known/openid-configuration" {
				discoveryAttempts.Add(1)
				http.Error(w, "Error code", http.StatusInternalServerError)
				return
			}
			if r.URL.Path == "/keys" {
				_, _ = fmt.Fprint(w, `{"keys":[]}`)
				return
			}
			http.NotFound(w, r)
		}))
		defer server.Close()

		_, err := newJwtValidator(t.Context(), nil, JwtValidationOptions{
			Issuer:                     server.URL,
			Http:                       server.Client(),
			StartupRetryMaxElapsedTime: 1 * time.Second,
		})

		if err == nil {
			t.Fatalf("expected an error")
		}

		if numberOfAttempts := discoveryAttempts.Load(); numberOfAttempts <= 1 { // atleast one retry
			t.Fatalf("discovery attempts = %d, want 2 or more attempts", numberOfAttempts)
		}
	})

	t.Run("hung request causes deadline exceeded", func(t *testing.T) {
		t.Parallel()

		var discoveryAttempts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			discoveryAttempts.Add(1)
			if r.URL.Path != "/.well-known/openid-configuration" {
				for {
					if r.Context().Err() != nil {
						break
					}
					time.Sleep(1 * time.Millisecond)
				}
				return
			}
			<-r.Context().Done() // keeps the http handler alive to reach the DeadlineExceeded error
		}))
		defer server.Close()

		_, err := newJwtValidator(t.Context(), nil, JwtValidationOptions{
			Issuer:                     server.URL,
			Http:                       server.Client(),
			StartupRetryMaxElapsedTime: 50 * time.Millisecond,
		})

		if err == nil {
			t.Fatalf("expected an error")
		}

		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}

		if numberOfAttempts := discoveryAttempts.Load(); numberOfAttempts != 1 {
			t.Fatalf("discovery attempts = %d, want 1", numberOfAttempts)
		}
	})

	t.Run("zero max elapsed time is a one shot attempt", func(t *testing.T) {
		t.Parallel()

		var discoveryAttempts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/.well-known/openid-configuration" {
				discoveryAttempts.Add(1)
				http.Error(w, "Error code", http.StatusInternalServerError)
				return
			}
			http.NotFound(w, r)
		}))
		defer server.Close()

		_, err := newJwtValidator(t.Context(), nil, JwtValidationOptions{
			Issuer:                     server.URL,
			Http:                       server.Client(),
			StartupRetryMaxElapsedTime: 0,
		})

		if err == nil {
			t.Fatalf("expected an error")
		}

		if numberOfAttempts := discoveryAttempts.Load(); numberOfAttempts != 1 {
			t.Fatalf("discovery attempts = %d, want 1", numberOfAttempts)
		}
	})

	t.Run("negative max elapsed time retries until context is cancelled", func(t *testing.T) {
		t.Parallel()

		var discoveryAttempts atomic.Int32
		keptRetrying := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/.well-known/openid-configuration" {
				if discoveryAttempts.Add(1) == 3 {
					close(keptRetrying)
				}
				http.Error(w, "Error code", http.StatusInternalServerError)
				return
			}
			<-r.Context().Done()
		}))
		defer server.Close()

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		errCh := make(chan error, 1)
		// Go routine to call newJwtValidator which will retry indefinitely until the context is cancelled
		go func() {
			_, err := newJwtValidator(ctx, nil, JwtValidationOptions{
				Issuer:                     server.URL,
				Http:                       server.Client(),
				StartupRetryMaxElapsedTime: -1,
			})
			errCh <- err
		}()

		// Wait for the retry to stop or timeout
		select {
		case <-keptRetrying:
			// Retry stopped because 3 attempts were made - pass
		case err := <-errCh:
			t.Fatalf("retry stopped before 3 attempts: %v (attempts=%d)", err, discoveryAttempts.Load())
		case <-time.After(5 * time.Second):
			t.Fatal("negative retry budget stopped before 3 discovery attempts, attempts = ", discoveryAttempts.Load())
		}

		cancel()

		select {
		case err := <-errCh:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled, got %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("retry did not stop after context cancellation")
		}

		if numberOfAttempts := discoveryAttempts.Load(); numberOfAttempts < 3 {
			t.Fatalf("discovery attempts = %d, want at least 3", numberOfAttempts)
		}
	})
}

// wantRequiredClaims is the spec for the always-required claims, kept apart from
// the production list so dropping one from requiredClaims fails a test.
var wantRequiredClaims = []string{
	"iss",
	"sub",
	"aud",
	"exp",
	"nbf",
	"iat",
	"jti",
	"scope",
}

// The issuer and audience every test validator expects. conformantClaims carries them.
const (
	testIssuer   = "https://issuer.example"
	testAudience = "catena-demo"
)

// testJwtOptions returns the options NewServer needs when authorization is on:
// signature validation off, with the issuer and audience conformantClaims carries.
func testJwtOptions() JwtValidationOptions {
	return JwtValidationOptions{
		InsecureSkipSignatureValidation: true,
		Issuer:                          testIssuer,
		Audience:                        []string{testAudience},
		AudienceMatch:                   AudienceMatchAll,
	}
}

// conformantClaims returns a claim set that satisfies the Catena access-token
// rules: every always-required claim, azp, client_id set, and sid omitted.
func conformantClaims(scope string) jwt.MapClaims {
	issued := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	expires := time.Date(3005, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	return jwt.MapClaims{
		"iss":       testIssuer,
		"sub":       "test-user",
		"aud":       testAudience,
		"exp":       float64(expires),
		"nbf":       float64(issued),
		"iat":       float64(issued),
		"jti":       "test-jti",
		"scope":     scope,
		"azp":       "test-client",
		"client_id": "test-client-id",
	}
}

func signTestToken(t *testing.T, method jwt.SigningMethod, key any, claims jwt.MapClaims) string {
	t.Helper()
	signed, err := jwt.NewWithClaims(method, claims).SignedString(key)
	if err != nil {
		t.Fatalf("SignedString() error = %v", err)
	}
	return signed
}

const testHMACSecret = "secret"

type jwtTestMode struct {
	name     string
	insecure bool
	options  JwtValidationOptions
}

func insecureJWTMode() jwtTestMode {
	return jwtTestMode{
		name:     "skip signature",
		insecure: true,
		options:  testJwtOptions(),
	}
}

func signedJWTMode() jwtTestMode {
	return jwtTestMode{
		name: "verify signature",
		options: JwtValidationOptions{
			AllowedAlgs:   []string{jwt.SigningMethodHS256.Alg()},
			Issuer:        testIssuer,
			Audience:      []string{testAudience},
			AudienceMatch: AudienceMatchAll,
		},
	}
}

func (m jwtTestMode) sign(t *testing.T, claims jwt.MapClaims) string {
	t.Helper()
	if m.insecure {
		return signTestToken(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, claims)
	}
	return signTestToken(t, jwt.SigningMethodHS256, []byte(testHMACSecret), claims)
}

func (m jwtTestMode) validator(t *testing.T, mutate func(*JwtValidationOptions)) *jwtValidator {
	t.Helper()
	opts := m.options
	if mutate != nil {
		mutate(&opts)
	}
	v := &jwtValidator{options: opts}
	if m.insecure {
		v.validateFn = v.validateClaims
		return v
	}
	v.keyfunc = func(*jwt.Token) (any, error) { return []byte(testHMACSecret), nil }
	v.validateFn = v.validateSignatureAndClaims
	return v
}

func requireJWTError(t *testing.T, err error, fragment string) {
	t.Helper()
	if err == nil {
		t.Fatalf("validateJwt() error = nil, want failure mentioning %q", fragment)
	}
	if !strings.Contains(err.Error(), fragment) {
		t.Fatalf("validateJwt() error = %v, want it to mention %q", err, fragment)
	}
}

func testValidClaims(t *testing.T, mode jwtTestMode, claims jwt.MapClaims) {
	t.Helper()
	token := mode.sign(t, claims)
	if _, _, err := mode.validator(t, nil).validateJwt(token); err != nil {
		t.Fatalf("validateJwt() error = %v", err)
	}
}

func testInvalidClaims(t *testing.T, mode jwtTestMode, claims jwt.MapClaims, fragment string) {
	t.Helper()
	token := mode.sign(t, claims)
	_, _, err := mode.validator(t, nil).validateJwt(token)
	requireJWTError(t, err, fragment)
}

func testCatenaClaims(t *testing.T, mode jwtTestMode) {
	t.Helper()

	t.Run("conformant token", func(t *testing.T) {
		testValidClaims(t, mode, conformantClaims("st2138:op"))
	})

	t.Run("audience array", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["aud"] = []string{"catena-demo"}
		testValidClaims(t, mode, claims)
	})

	for _, name := range wantRequiredClaims {
		t.Run("missing "+name, func(t *testing.T) {
			claims := conformantClaims("st2138:op")
			delete(claims, name)
			testInvalidClaims(t, mode, claims, name)
		})
	}

	t.Run("only azp", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		delete(claims, "client_id")
		testValidClaims(t, mode, claims)
	})

	t.Run("only client_id", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		delete(claims, "azp")
		testValidClaims(t, mode, claims)
	})

	t.Run("neither azp nor client_id", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		delete(claims, "azp")
		delete(claims, "client_id")
		testInvalidClaims(t, mode, claims, "azp or client_id")
	})

	t.Run("empty, but present azp", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["azp"] = ""
		testInvalidClaims(t, mode, claims, "azp")
	})

	t.Run("empty, but present client_id", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["client_id"] = ""
		testInvalidClaims(t, mode, claims, "client_id")
	})

	t.Run("without sid", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		delete(claims, "sid")
		testValidClaims(t, mode, claims)
	})

	t.Run("sid present", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["sid"] = "session-1"
		testValidClaims(t, mode, claims)
	})

	t.Run("empty, but present sid", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["sid"] = ""
		testInvalidClaims(t, mode, claims, "sid")
	})

	t.Run("empty, but present sub", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["sub"] = ""
		testInvalidClaims(t, mode, claims, "sub")
	})

	t.Run("empty, but present jti", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["jti"] = ""
		testInvalidClaims(t, mode, claims, "jti")
	})

	t.Run("empty scope", func(t *testing.T) {
		testValidClaims(t, mode, conformantClaims(""))
	})

	t.Run("wrong type jti", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["jti"] = 1
		testInvalidClaims(t, mode, claims, "jti")
	})

	t.Run("wrong type azp", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["azp"] = 1
		testInvalidClaims(t, mode, claims, "azp")
	})

	t.Run("wrong type client_id", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["client_id"] = 1
		testInvalidClaims(t, mode, claims, "client_id")
	})

	t.Run("wrong type scope", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["scope"] = []string{"st2138:op"}
		testInvalidClaims(t, mode, claims, "scope")
	})

	t.Run("wrong type sub", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["sub"] = 1
		testInvalidClaims(t, mode, claims, "sub")
	})

	t.Run("wrong type sid", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["sid"] = 1
		testInvalidClaims(t, mode, claims, "sid")
	})

	t.Run("wrong type aud", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["aud"] = 1
		testInvalidClaims(t, mode, claims, "aud")
	})

	t.Run("wrong type iss", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["iss"] = 1
		testInvalidClaims(t, mode, claims, "iss")
	})

	t.Run("wrong type exp", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["exp"] = "1"
		testInvalidClaims(t, mode, claims, "exp")
	})

	t.Run("wrong type nbf", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["nbf"] = "1"
		testInvalidClaims(t, mode, claims, "nbf")
	})

	t.Run("wrong type iat", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["iat"] = "1"
		testInvalidClaims(t, mode, claims, "iat")
	})

	// Issuer and audience are always compared. The jwt library also treats an
	// empty value as missing, so "" and [] are rejected the same way as an absent claim.
	t.Run("issuer mismatch", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["iss"] = "https://other.example"
		testInvalidClaims(t, mode, claims, "iss")
	})

	t.Run("empty, but present iss", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["iss"] = ""
		testInvalidClaims(t, mode, claims, "iss")
	})

	t.Run("audience mismatch", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["aud"] = "some-other-audience"
		testInvalidClaims(t, mode, claims, "aud")
	})

	t.Run("empty, but present aud", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["aud"] = ""
		testInvalidClaims(t, mode, claims, "aud")
	})

	t.Run("empty audience array", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["aud"] = []string{}
		testInvalidClaims(t, mode, claims, "aud")
	})

	t.Run("audience array with a match", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["aud"] = []string{"some-other-audience", testAudience}
		testValidClaims(t, mode, claims)
	})

	t.Run("audience array without a match", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["aud"] = []string{"some-other-audience", "another-audience"}
		testInvalidClaims(t, mode, claims, "audience")
	})

	// validateWithAudience validates a token whose aud is tokenAud against the
	// expected audiences and match mode.
	validateWithAudience := func(t *testing.T, tokenAud any, match AudienceMatch, expected ...string) error {
		t.Helper()
		claims := conformantClaims("st2138:op")
		claims["aud"] = tokenAud
		_, _, err := mode.validator(t, func(opts *JwtValidationOptions) {
			opts.Audience = expected
			opts.AudienceMatch = match
		}).validateJwt(mode.sign(t, claims))
		return err
	}

	t.Run("any of several expected audiences", func(t *testing.T) {
		if err := validateWithAudience(t, "aud-b", AudienceMatchAny, "aud-a", "aud-b"); err != nil {
			t.Fatalf("validateJwt() error = %v", err)
		}
		if err := validateWithAudience(t, "aud-c", AudienceMatchAny, "aud-a", "aud-b"); err == nil {
			t.Fatal("validateJwt() error = nil, want an audience mismatch")
		}
	})

	t.Run("all expected audiences", func(t *testing.T) {
		if err := validateWithAudience(t, []string{"aud-a", "aud-b", "aud-c"}, AudienceMatchAll, "aud-a", "aud-b"); err != nil {
			t.Fatalf("validateJwt() error = %v", err)
		}
		if err := validateWithAudience(t, []string{"aud-a", "aud-c"}, AudienceMatchAll, "aud-a", "aud-b"); err == nil {
			t.Fatal("validateJwt() error = nil, want a missing audience")
		}
		if err := validateWithAudience(t, "aud-a", AudienceMatchAll, "aud-a", "aud-b"); err == nil {
			t.Fatal("validateJwt() error = nil, want a missing audience")
		}
	})

	// A zero date is the Unix epoch.
	t.Run("nbf of zero", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["nbf"] = float64(0)
		testValidClaims(t, mode, claims)
	})

	t.Run("iat of zero", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["iat"] = float64(0)
		testValidClaims(t, mode, claims)
	})

	t.Run("exp of zero is expired", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["exp"] = float64(0)
		testInvalidClaims(t, mode, claims, "expired")
	})

	now := time.Now()
	validExp := now.Add(time.Hour)
	validNbf := now.Add(-time.Hour)
	validIat := now.Add(-time.Hour)

	timeCases := []struct {
		name    string
		exp     time.Time
		nbf     time.Time
		iat     time.Time
		leeway  time.Duration
		wantErr string
	}{
		{name: "expired", exp: now.Add(-time.Minute), nbf: validNbf, iat: validIat, wantErr: "expired"},
		{name: "not yet valid", exp: validExp, nbf: now.Add(time.Minute), iat: validIat, wantErr: "not valid yet"},
		{name: "future iat", exp: validExp, nbf: validNbf, iat: now.Add(time.Minute), wantErr: "used before issued"},
		{name: "exp within leeway", exp: now.Add(-30 * time.Second), nbf: validNbf, iat: validIat, leeway: 2 * time.Minute},
		{name: "exp outside leeway", exp: now.Add(-3 * time.Minute), nbf: validNbf, iat: validIat, leeway: 2 * time.Minute, wantErr: "expired"},
		{name: "nbf within leeway", exp: validExp, nbf: now.Add(30 * time.Second), iat: validIat, leeway: 2 * time.Minute},
		{name: "nbf outside leeway", exp: validExp, nbf: now.Add(3 * time.Minute), iat: validIat, leeway: 2 * time.Minute, wantErr: "not valid yet"},
		{name: "iat within leeway", exp: validExp, nbf: validNbf, iat: now.Add(30 * time.Second), leeway: 2 * time.Minute},
		{name: "iat outside leeway", exp: validExp, nbf: validNbf, iat: now.Add(3 * time.Minute), leeway: 2 * time.Minute, wantErr: "used before issued"},
	}
	for _, tc := range timeCases {
		t.Run(tc.name, func(t *testing.T) {
			claims := conformantClaims("st2138:op")
			claims["exp"] = float64(tc.exp.Unix())
			claims["nbf"] = float64(tc.nbf.Unix())
			claims["iat"] = float64(tc.iat.Unix())
			token := mode.sign(t, claims)
			_, _, err := mode.validator(t, func(opts *JwtValidationOptions) {
				opts.Leeway = tc.leeway
			}).validateJwt(token)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("validateJwt() error = %v", err)
				}
				return
			}
			requireJWTError(t, err, tc.wantErr)
		})
	}

	for _, claim := range []string{"exp", "nbf", "iat"} {
		t.Run(claim+" overflow", func(t *testing.T) {
			claims := conformantClaims("st2138:op")
			claims[claim] = float64(1 << 64)
			testInvalidClaims(t, mode, claims, claim)

			claims[claim] = float64(-1 << 64)
			testInvalidClaims(t, mode, claims, claim)

			claims[claim] = math.Nextafter(float64(1<<63), 0)
			testInvalidClaims(t, mode, claims, claim)

			if claim == "exp" {
				// The jwt library will return future value errors for nbf and iat, but not exp,
				// so don't have to worry about overflows at this value.
				claims[claim] = float64(maxTimeClaim + 1)
				testInvalidClaims(t, mode, claims, claim)
			}
		})
	}
}

func TestRequiredClaims(t *testing.T) {
	// exp, nbf, and iat are also enforced by parser options. They must stay in
	// the list so the full required set is readable in one place.
	if !slices.Equal(requiredClaims, wantRequiredClaims) {
		t.Fatalf("requiredClaims = %v, want %v", requiredClaims, wantRequiredClaims)
	}
}

func TestJwtValidator_validateJwt(t *testing.T) {
	expiry := time.Date(2026, time.November, 16, 12, 0, 0, 0, time.UTC)
	pretendString := "ThisIsNotARealTokenButWeCanPretend"
	t.Run("success", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["foo"] = "bar"
		claims["exp"] = float64(expiry.Unix())
		validator := &jwtValidator{
			validateFn: func(tokenString string, parseOptions []jwt.ParserOption) (*jwt.Token, error) {
				if tokenString != pretendString {
					t.Fatalf("validateFn got tokenString = %q, want %q", tokenString, pretendString)
				}
				return &jwt.Token{Claims: claims}, nil
			},
		}
		token, tokenExpiry, err := validator.validateJwt(pretendString)
		if !tokenExpiry.Equal(expiry) {
			t.Fatalf("validateJwt() got expiry = %v, want %v", tokenExpiry, expiry)
		}
		if err != nil {
			t.Fatalf("validateJwt() error = %v", err)
		}
		got, ok := token.Claims.(jwt.MapClaims)
		if !ok {
			t.Fatalf("validateJwt() got claims of type %T, want jwt.MapClaims", token.Claims)
		}
		if got["foo"] != "bar" {
			t.Fatalf("validateJwt() got claims[\"foo\"] = %v, want \"bar\"", got["foo"])
		}
	})

	t.Run("validation error", func(t *testing.T) {
		validator := &jwtValidator{
			validateFn: func(tokenString string, parseOptions []jwt.ParserOption) (*jwt.Token, error) {
				return nil, errors.New("validation failed")
			},
		}
		_, _, err := validator.validateJwt(pretendString)
		if err == nil || !strings.Contains(err.Error(), "validation failed") {
			t.Fatalf("validateJwt() error = %v, want validation failed", err)
		}
	})

	t.Run("empty token", func(t *testing.T) {
		validator := &jwtValidator{}
		_, _, err := validator.validateJwt("")
		if err == nil || !strings.Contains(err.Error(), "jwt is required") {
			t.Fatalf("validateJwt() error = %v, want jwt is required", err)
		}
	})

	t.Run("uninitialized validator", func(t *testing.T) {
		validator := &jwtValidator{}
		_, _, err := validator.validateJwt(pretendString)
		if err == nil || !strings.Contains(err.Error(), "jwt validator is not properly initialized") {
			t.Fatalf("validateJwt() error = %v, want jwt validator is not properly initialized", err)
		}
	})

	t.Run("with claims", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["aud"] = "aud-a"
		claims["iss"] = "issuer-a"
		validator := &jwtValidator{
			options: JwtValidationOptions{
				AllowedAlgs: []string{jwt.SigningMethodHS256.Alg()},
				Audience:    []string{"aud-a"},
				Issuer:      "issuer-a",
				Leeway:      10,
			},
			validateFn: func(tokenString string, parseOptions []jwt.ParserOption) (*jwt.Token, error) {
				if tokenString != pretendString {
					t.Fatalf("validateFn got tokenString = %q, want %q", tokenString, pretendString)
				}
				// valid methods, exp, nbf, iat, issuer, audience, and leeway.
				if len(parseOptions) != 7 {
					t.Fatalf("validateFn got %d parseOptions, want 7", len(parseOptions))
				}
				return &jwt.Token{Claims: claims}, nil
			},
		}
		_, _, err := validator.validateJwt(pretendString)
		if err != nil {
			t.Fatalf("validateJwt() error = %v", err)
		}
	})

	for _, mode := range []jwtTestMode{insecureJWTMode(), signedJWTMode()} {
		t.Run(mode.name, func(t *testing.T) {
			testCatenaClaims(t, mode)
		})
	}
}

// TestJwtValidator_getTokenExpiry verifies how a token's "exp" claim becomes the connections expiry.
// The configured leeway is added and a token without leeway returns the zero time meaning it does not expire.
// A malformed claim or nil token is an error
func TestJwtValidator_getTokenExpiry(t *testing.T) {
	exp := time.Date(2026, time.November, 16, 12, 0, 0, 0, time.UTC)

	t.Run("expiration without leeway", func(t *testing.T) {
		v := &jwtValidator{}
		got, err := v.getTokenExpiry(&jwt.Token{Claims: jwt.MapClaims{"exp": float64(exp.Unix())}})
		if err != nil {
			t.Fatalf("getTokenExpiry() error = %v", err)
		}
		if !got.Equal(exp) {
			t.Errorf("getTokenExpiry() = %v, want %v", got, exp)
		}
	})

	t.Run("exp plus leeway", func(t *testing.T) {
		v := &jwtValidator{options: JwtValidationOptions{Leeway: 30 * time.Second}}
		got, err := v.getTokenExpiry(&jwt.Token{Claims: jwt.MapClaims{"exp": float64(exp.Unix())}})
		if err != nil {
			t.Fatalf("getTokenExpiry() error = %v", err)
		}
		if want := exp.Add(30 * time.Second); !got.Equal(want) {
			t.Errorf("getTokenExpiry() = %v, want %v", got, want)
		}
	})

	t.Run("negative leeway is ignored", func(t *testing.T) {
		v := &jwtValidator{options: JwtValidationOptions{Leeway: -time.Minute}}
		got, err := v.getTokenExpiry(&jwt.Token{Claims: jwt.MapClaims{"exp": float64(exp.Unix())}})
		if err != nil {
			t.Fatalf("getTokenExpiry() error = %v", err)
		}
		if !got.Equal(exp) {
			t.Errorf("getTokenExpiry() = %v, want %v", got, exp)
		}
	})

	t.Run("no exp", func(t *testing.T) {
		v := &jwtValidator{options: JwtValidationOptions{Leeway: 30 * time.Second}}
		got, err := v.getTokenExpiry(&jwt.Token{Claims: jwt.MapClaims{"foo": "bar"}})
		if err != nil {
			t.Fatalf("getTokenExpiry() error = %v", err)
		}
		if !got.IsZero() {
			t.Errorf("getTokenExpiry() = %v, want zero", got)
		}
	})

	t.Run("malformed exp", func(t *testing.T) {
		v := &jwtValidator{}
		_, err := v.getTokenExpiry(&jwt.Token{Claims: jwt.MapClaims{"exp": "tomorrow"}})
		if err == nil || !strings.Contains(err.Error(), "unable to get expiration time") {
			t.Fatalf("getTokenExpiry() error = %v, want unable to get expiration time", err)
		}
	})

	t.Run("nil token", func(t *testing.T) {
		v := &jwtValidator{}
		if _, err := v.getTokenExpiry(nil); err == nil || !strings.Contains(err.Error(), "token or claims are required") {
			t.Fatalf("getTokenExpiry() error = %v, want token or claims are required", err)
		}
	})
}

func TestJwtValidator_validateClaims(t *testing.T) {
	validator := &jwtValidator{}

	t.Run("success", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["foo"] = "bar"
		tokenString := signTestToken(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, claims)

		token, err := validator.validateClaims(tokenString, nil)
		if err != nil {
			t.Fatalf("validateClaims() error = %v", err)
		}
		got, ok := token.Claims.(jwt.MapClaims)
		if !ok {
			t.Fatalf("validateClaims() got claims of type %T, want jwt.MapClaims", token.Claims)
		}
		if got["foo"] != "bar" {
			t.Fatalf("validateClaims() got claims[\"foo\"] = %v, want \"bar\"", got["foo"])
		}
	})

	t.Run("invalid token", func(t *testing.T) {
		_, err := validator.validateClaims("not a token", nil)
		if err == nil || !strings.Contains(err.Error(), "token contains an invalid number of segments") {
			t.Fatalf("validateClaims() error = %v, want token contains an invalid number of segments", err)
		}
	})

	t.Run("missing claims", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		delete(claims, "aud")
		tokenString := signTestToken(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, claims)
		_, err := validator.validateClaims(tokenString, []jwt.ParserOption{jwt.WithAudience("aud-a")})
		if err == nil || !strings.Contains(err.Error(), "token is missing required claim: aud") {
			t.Fatalf("validateClaims() error = %v, want token is missing required claim: aud", err)
		}
	})
}

func TestJwtValidator_validateSignatureAndClaims(t *testing.T) {
	validator := &jwtValidator{
		keyfunc: func(token *jwt.Token) (any, error) {
			return []byte("secret"), nil
		},
	}

	t.Run("success", func(t *testing.T) {
		claims := conformantClaims("st2138:op")
		claims["foo"] = "bar"
		tokenString := signTestToken(t, jwt.SigningMethodHS256, []byte("secret"), claims)

		token, err := validator.validateSignatureAndClaims(tokenString, nil)
		if err != nil {
			t.Fatalf("validateSignatureAndClaims() error = %v", err)
		}
		got, ok := token.Claims.(jwt.MapClaims)
		if !ok {
			t.Fatalf("validateSignatureAndClaims() got claims of type %T, want jwt.MapClaims", token.Claims)
		}
		if got["foo"] != "bar" {
			t.Fatalf("validateSignatureAndClaims() got claims[\"foo\"] = %v, want \"bar\"", got["foo"])
		}
	})

	t.Run("invalid signature", func(t *testing.T) {
		tokenString := signTestToken(t, jwt.SigningMethodHS256, []byte("wrong secret"), conformantClaims("st2138:op"))

		_, err := validator.validateSignatureAndClaims(tokenString, nil)
		if err == nil || !strings.Contains(err.Error(), "signature is invalid") {
			t.Fatalf("validateSignatureAndClaims() error = %v, want signature is invalid", err)
		}
	})

	t.Run("keyfunc not initialized", func(t *testing.T) {
		v := &jwtValidator{}
		tokenString := signTestToken(t, jwt.SigningMethodHS256, []byte("secret"), conformantClaims("st2138:op"))
		_, err := v.validateSignatureAndClaims(tokenString, nil)
		if err == nil || !strings.Contains(err.Error(), "keyfunc is not initialized") {
			t.Fatalf("validateSignatureAndClaims() error = %v, want keyfunc is not initialized", err)
		}
	})
}

func TestDiscoverJWKSEndpoint(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		var server *httptest.Server
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/.well-known/openid-configuration" {
				t.Fatalf("unexpected path: %s", r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"jwks_uri":"%s/keys"}`, server.URL)
		}))
		defer server.Close()

		jwksURL, err := discoverJWKSEndpoint(context.Background(), server.URL, server.Client())
		if err != nil {
			t.Fatalf("discoverJWKSEndpoint() error = %v", err)
		}

		want := server.URL + "/keys"
		if jwksURL != want {
			t.Fatalf("discoverJWKSEndpoint() got = %q, want = %q", jwksURL, want)
		}
	})

	// A nil client must fall back to http.DefaultClient rather than panic. The
	// httptest server listens on localhost so http.DefaultClient can reach it.
	t.Run("nil client uses default", func(t *testing.T) {
		var server *httptest.Server
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/.well-known/openid-configuration" {
				t.Fatalf("unexpected path: %s", r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"jwks_uri":"%s/keys"}`, server.URL)
		}))
		defer server.Close()

		jwksURL, err := discoverJWKSEndpoint(context.Background(), server.URL, nil)
		if err != nil {
			t.Fatalf("discoverJWKSEndpoint() error = %v", err)
		}

		want := server.URL + "/keys"
		if jwksURL != want {
			t.Fatalf("discoverJWKSEndpoint() got = %q, want = %q", jwksURL, want)
		}
	})

	t.Run("empty issuer", func(t *testing.T) {
		_, err := discoverJWKSEndpoint(context.Background(), "  ", http.DefaultClient)
		if err == nil || !strings.Contains(err.Error(), "issuer is required") {
			t.Fatalf("discoverJWKSEndpoint() error = %v, want issuer is required", err)
		}

		if _, ok := errors.AsType[*backoff.PermanentError](err); !ok {
			t.Fatalf("discoverJWKSEndpoint() error = %v, want backoff.PermanentError", err)
		}

	})

	t.Run("build request error", func(t *testing.T) {
		_, err := discoverJWKSEndpoint(context.Background(), "http://[::1", http.DefaultClient)
		if err == nil || !strings.Contains(err.Error(), "build request") {
			t.Fatalf("discoverJWKSEndpoint() error = %v, want build request", err)
		}

		if _, ok := errors.AsType[*backoff.PermanentError](err); !ok {
			t.Fatalf("discoverJWKSEndpoint() error = %v, want backoff.PermanentError", err)
		}
	})

	t.Run("perform request error", func(t *testing.T) {
		transport := &http.Transport{
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				return nil, errors.New("network down")
			},
		}
		t.Cleanup(transport.CloseIdleConnections)

		client := &http.Client{
			Transport: transport,
		}
		_, err := discoverJWKSEndpoint(context.Background(), "https://issuer.example", client)
		if err == nil || !strings.Contains(err.Error(), "perform request") {
			t.Fatalf("discoverJWKSEndpoint() error = %v, want perform request", err)
		}
	})

	t.Run("decode response error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{not json"))
		}))
		defer server.Close()

		_, err := discoverJWKSEndpoint(context.Background(), server.URL, server.Client())
		if err == nil || !strings.Contains(err.Error(), "decode response") {
			t.Fatalf("discoverJWKSEndpoint() error = %v, want decode response", err)
		}

		if _, ok := errors.AsType[*backoff.PermanentError](err); !ok {
			t.Fatalf("discoverJWKSEndpoint() error = %v, want backoff.PermanentError", err)
		}
	})

	t.Run("missing jwks_uri", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"issuer":"example"}`))
		}))
		defer server.Close()

		_, err := discoverJWKSEndpoint(context.Background(), server.URL, server.Client())
		if err == nil || !strings.Contains(err.Error(), "jwks_uri not found") {
			t.Fatalf("discoverJWKSEndpoint() error = %v, want jwks_uri not found", err)
		}

		if _, ok := errors.AsType[*backoff.PermanentError](err); !ok {
			t.Fatalf("discoverJWKSEndpoint() error = %v, want backoff.PermanentError", err)
		}
	})
}

func TestDiscoverJWKSEndpoint_StatusCodeErrors(t *testing.T) {

	t.Run("response status 101 error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "switching protocols", http.StatusSwitchingProtocols)
		}))
		defer server.Close()

		_, err := discoverJWKSEndpoint(context.Background(), server.URL, server.Client())
		if err == nil {
			t.Fatalf("expected an error")
		}

		if !strings.Contains(err.Error(), "unexpected status") {
			t.Fatalf("unexpected error: %v, want unexpected status", err)
		}

		if _, ok := errors.AsType[*backoff.PermanentError](err); ok {
			t.Fatalf("unexpected backoff.PermanentError: %v", err)
		}
	})

	t.Run("response status 300 error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "multiple choices", http.StatusMultipleChoices)
		}))
		defer server.Close()

		_, err := discoverJWKSEndpoint(context.Background(), server.URL, server.Client())
		if err == nil {
			t.Fatalf("expected an error")
		}

		if !strings.Contains(err.Error(), "unexpected status") {
			t.Fatalf("unexpected error: %v, want unexpected status", err)
		}

		if _, ok := errors.AsType[*backoff.PermanentError](err); ok {
			t.Fatalf("unexpected backoff.PermanentError: %v", err)
		}
	})

	t.Run("response status 500 error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "internal server error", http.StatusInternalServerError)
		}))
		defer server.Close()

		_, err := discoverJWKSEndpoint(context.Background(), server.URL, server.Client())
		if err == nil {
			t.Fatalf("expected an error")
		}

		if !strings.Contains(err.Error(), "unexpected status") {
			t.Fatalf("unexpected error: %v, want unexpected status", err)
		}

		if _, ok := errors.AsType[*backoff.PermanentError](err); ok {
			t.Fatalf("unexpected backoff.PermanentError: %v", err)
		}
	})

	t.Run("response status 400 error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "bad request", http.StatusBadRequest)
		}))
		defer server.Close()

		_, err := discoverJWKSEndpoint(context.Background(), server.URL, server.Client())
		if err == nil {
			t.Fatalf("expected an error")
		}

		if _, ok := errors.AsType[*backoff.PermanentError](err); !ok {
			t.Fatalf("discoverJWKSEndpoint() error = %v, want backoff.PermanentError", err)
		}
	})

	t.Run("response status 408 error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "request timeout", http.StatusRequestTimeout)
		}))
		defer server.Close()

		_, err := discoverJWKSEndpoint(context.Background(), server.URL, server.Client())
		if err == nil {
			t.Fatalf("expected an error")
		}

		if !strings.Contains(err.Error(), "unexpected status") {
			t.Fatalf("unexpected error: %v, want unexpected status", err)
		}

		if _, ok := errors.AsType[*backoff.PermanentError](err); ok {
			t.Fatalf("unexpected backoff.PermanentError: %v", err)
		}
	})

	t.Run("response status 429 error", func(t *testing.T) {

		t.Run("with retry-after seconds", func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "2")
				http.Error(w, "too many requests", http.StatusTooManyRequests)
			}))
			defer server.Close()

			_, err := discoverJWKSEndpoint(context.Background(), server.URL, server.Client())
			var retryAfter *backoff.RetryAfterError
			if !errors.As(err, &retryAfter) {
				t.Fatalf("discoverJWKSEndpoint() error = %v, want RetryAfterError", err)
			}
			if retryAfter.Duration != 2*time.Second {
				t.Fatalf("Retry-After duration = %s, want 2s", retryAfter.Duration)
			}
		})

		t.Run("retry-after HTTP-date", func(t *testing.T) {
			when := time.Now().Add(2 * time.Second).UTC()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", when.Format(http.TimeFormat))
				http.Error(w, "too many requests", http.StatusTooManyRequests)
			}))
			defer server.Close()

			_, err := discoverJWKSEndpoint(context.Background(), server.URL, server.Client())
			var retryAfter *backoff.RetryAfterError
			if !errors.As(err, &retryAfter) {
				t.Fatalf("discoverJWKSEndpoint() error = %v, want RetryAfterError", err)
			}
			if retryAfter.Duration < time.Second || retryAfter.Duration > 2*time.Second {
				t.Fatalf("Retry-After duration = %s, want around 2s", retryAfter.Duration)
			}
		})

		t.Run("without retry-after stays retriable", func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "too many requests", http.StatusTooManyRequests)
			}))
			defer server.Close()

			_, err := discoverJWKSEndpoint(context.Background(), server.URL, server.Client())
			if err == nil || !strings.Contains(err.Error(), "unexpected status") {
				t.Fatalf("discoverJWKSEndpoint() error = %v, want unexpected status", err)
			}
			var retryAfter *backoff.RetryAfterError
			if errors.As(err, &retryAfter) {
				t.Fatalf("discoverJWKSEndpoint() unexpectedly returned RetryAfterError: %v", err)
			}
			var permanent *backoff.PermanentError
			if errors.As(err, &permanent) {
				t.Fatalf("discoverJWKSEndpoint() unexpectedly returned PermanentError: %v", err)
			}
		})

		t.Run("invalid retry-after stays retriable", func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "later")
				http.Error(w, "too many requests", http.StatusTooManyRequests)
			}))
			defer server.Close()

			_, err := discoverJWKSEndpoint(context.Background(), server.URL, server.Client())
			var retryAfter *backoff.RetryAfterError
			if errors.As(err, &retryAfter) {
				t.Fatalf("discoverJWKSEndpoint() unexpectedly returned RetryAfterError: %v", err)
			}
		})

		t.Run("negative retry-after stays retriable", func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "-1")
				http.Error(w, "too many requests", http.StatusTooManyRequests)
			}))
			defer server.Close()

			_, err := discoverJWKSEndpoint(context.Background(), server.URL, server.Client())
			if err == nil || !strings.Contains(err.Error(), "unexpected status") {
				t.Fatalf("discoverJWKSEndpoint() error = %v, want unexpected status", err)
			}

			var retryAfter *backoff.RetryAfterError
			if errors.As(err, &retryAfter) {
				t.Fatalf("discoverJWKSEndpoint() unexpectedly returned RetryAfterError: %v", err)
			}
		})

		t.Run("past retry-after HTTP-date stays retriable", func(t *testing.T) {
			when := time.Now().Add(-time.Minute).UTC()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", when.Format(http.TimeFormat))
				http.Error(w, "too many requests", http.StatusTooManyRequests)
			}))
			defer server.Close()

			_, err := discoverJWKSEndpoint(context.Background(), server.URL, server.Client())
			if err == nil || !strings.Contains(err.Error(), "unexpected status") {
				t.Fatalf("discoverJWKSEndpoint() error = %v, want unexpected status", err)
			}

			var retryAfter *backoff.RetryAfterError
			if errors.As(err, &retryAfter) {
				t.Fatalf("discoverJWKSEndpoint() unexpectedly returned RetryAfterError: %v", err)
			}
		})

		t.Run("overflow retry-after stays retriable", func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", strconv.FormatInt(math.MaxInt64, 10))
				http.Error(w, "too many requests", http.StatusTooManyRequests)
			}))
			defer server.Close()

			_, err := discoverJWKSEndpoint(context.Background(), server.URL, server.Client())
			if err == nil || !strings.Contains(err.Error(), "unexpected status") {
				t.Fatalf("discoverJWKSEndpoint() error = %v, want unexpected status", err)
			}

			var retryAfter *backoff.RetryAfterError
			if errors.As(err, &retryAfter) {
				t.Fatalf("discoverJWKSEndpoint() unexpectedly returned RetryAfterError: %v", err)
			}

			var permanent *backoff.PermanentError
			if errors.As(err, &permanent) {
				t.Fatalf("discoverJWKSEndpoint() unexpectedly returned PermanentError: %v", err)
			}
		})

	})

}

func TestClassifyDiscoveryError(t *testing.T) {
	t.Run("nil", func(t *testing.T) {
		if err := classifyDiscoveryError(t.Context(), nil); err != nil {
			t.Fatalf("classifyDiscoveryError(nil) = %v, want nil", err)
		}
	})

	t.Run("network error is transient", func(t *testing.T) {
		networkErr := errors.New("network down")
		err := classifyDiscoveryError(t.Context(), &url.Error{
			Op:  "get",
			URL: "https://issuer.example",
			Err: networkErr,
		})

		if err == nil {
			t.Fatalf("classifyDiscoveryError() error = nil, want error")
		}

		if _, ok := errors.AsType[*backoff.PermanentError](err); ok {
			t.Fatalf("unexpected backoff.PermanentError: %v", err)
		}

		if _, ok := errors.AsType[*url.Error](err); !ok {
			t.Fatalf("classifyDiscoveryError() error = %v, want *url.Error", err)
		}

		if !errors.Is(err, networkErr) {
			t.Fatalf("classifyDiscoveryError() error = %v, want network down", err)
		}
	})

	t.Run("context canceled is permanent", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		err := classifyDiscoveryError(ctx, context.Canceled)
		if _, ok := errors.AsType[*backoff.PermanentError](err); !ok {
			t.Fatalf("classifyDiscoveryError() error = %v, want backoff.PermanentError", err)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("classifyDiscoveryError() error = %v, want context.Canceled", err)
		}
	})

	t.Run("deadline exceeded is permanent", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Nanosecond)
		defer cancel()

		err := classifyDiscoveryError(ctx, context.DeadlineExceeded)
		if _, ok := errors.AsType[*backoff.PermanentError](err); !ok {
			t.Fatalf("classifyDiscoveryError() error = %v, want backoff.PermanentError", err)
		}
	})

	t.Run("non network error is permanent", func(t *testing.T) {
		networkErr := errors.New("test-error")
		err := classifyDiscoveryError(t.Context(), networkErr)
		if _, ok := errors.AsType[*backoff.PermanentError](err); !ok {
			t.Fatalf("classifyDiscoveryError() error = %v, want backoff.PermanentError", err)
		}
		if _, ok := errors.AsType[*url.Error](err); ok {
			t.Fatalf("unexpected *url.Error: %v", err)
		}
		if !errors.Is(err, networkErr) {
			t.Fatalf("unexpected error: %v, want %v", err, networkErr)
		}
	})
}

func TestExtractTokenScopes_NonMapClaims(t *testing.T) {
	token := &jwt.Token{
		Claims: &jwt.RegisteredClaims{
			Subject: "test-user",
		},
	}

	readScopes, writeScopes := extractTokenScopes(token)

	if len(readScopes) != 0 {
		t.Errorf("expected no read scopes for non-map claims, got %v", readScopes)
	}
	if len(writeScopes) != 0 {
		t.Errorf("expected no write scopes for non-map claims, got %v", writeScopes)
	}
}

func TestExtractTokenScopes_MissingScopeClaim(t *testing.T) {
	token := &jwt.Token{
		Claims: jwt.MapClaims{
			"sub": "test-user",
		},
	}

	readScopes, writeScopes := extractTokenScopes(token)

	if len(readScopes) != 0 {
		t.Errorf("expected no read scopes when scope claim is absent, got %v", readScopes)
	}
	if len(writeScopes) != 0 {
		t.Errorf("expected no write scopes when scope claim is absent, got %v", writeScopes)
	}
}

func TestExtractTokenScopes_NonStringScopeClaim(t *testing.T) {
	token := &jwt.Token{
		Claims: jwt.MapClaims{
			"scope": []string{st2138.ScopeOp},
		},
	}

	readScopes, writeScopes := extractTokenScopes(token)

	if len(readScopes) != 0 {
		t.Errorf("expected no read scopes for non-string scope claim, got %v", readScopes)
	}
	if len(writeScopes) != 0 {
		t.Errorf("expected no write scopes for non-string scope claim, got %v", writeScopes)
	}
}

func TestExtractTokenScopes_SplitsReadAndWriteScopes(t *testing.T) {
	token := &jwt.Token{
		Claims: jwt.MapClaims{
			"scope": "st2138:mon st2138:cfg:w custom:w",
		},
	}

	readScopes, writeScopes := extractTokenScopes(token)

	for _, scopeName := range []string{"st2138:mon", "st2138:cfg", "custom"} {
		if _, ok := readScopes[scopeName]; !ok {
			t.Errorf("expected read scopes to include %s, got %v", scopeName, readScopes)
		}
	}
	for _, scopeName := range []string{"st2138:cfg", "custom"} {
		if _, ok := writeScopes[scopeName]; !ok {
			t.Errorf("expected write scopes to include %s, got %v", scopeName, writeScopes)
		}
	}
	if _, ok := writeScopes["st2138:mon"]; ok {
		t.Errorf("expected read-only scope to be omitted from write scopes, got %v", writeScopes)
	}
	if _, ok := readScopes["st2138:cfg:w"]; ok {
		t.Errorf("expected suffixed write scope to be normalized out of read scopes, got %v", readScopes)
	}
	if _, ok := writeScopes["st2138:cfg:w"]; ok {
		t.Errorf("expected suffixed write scope to be normalized out of write scopes, got %v", writeScopes)
	}
}
