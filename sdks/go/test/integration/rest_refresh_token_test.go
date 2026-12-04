//go:build integration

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

package integration_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/rossvideo/catena/sdks/go/pkg/catena"
	"github.com/rossvideo/catena/sdks/go/pkg/st2138"
	"github.com/rossvideo/catena/sdks/go/pkg/transports/rest"
)

// Runs the real server behind the REST transport. Two SSE streams share a
// short-lived token; only stream A is refreshed, through the real access route
// so the mux and handleAccess are exercised. Stream B must end with a
// token-expired error while stream A survives past the original expiry and
// still receives broadcasts.
func TestREST_HandleRefreshToken(t *testing.T) {

	// Dev mode keeps the "JWS token expired" text in the SSE error event, which
	// production mode would replace with a generic message.
	server := newServer(t, catena.ServerOptions{
		AuthzEnabled: true,
		IsDev:        true,
		JwtOptions: catena.JwtValidationOptions{
			InsecureSkipSignatureValidation: true,
		},
	})
	port := registerOnFreePort(t, server, func(port int) catena.Transport {
		opts := rest.DefaultOptions()
		opts.Port = port
		return rest.NewTransport(opts)
	})
	baseURL := fmt.Sprintf("http://127.0.0.1:%d/st2138-api/v1", port)

	client := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(client.CloseIdleConnections)

	tokenString := func(sid string, exp time.Time) string {
		token := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{
			"sid":   sid,
			"scope": st2138.ScopeMon,
			"exp":   exp.Unix(),
		})
		signed, err := token.SignedString(jwt.UnsafeAllowNoneSignatureType)
		if err != nil {
			t.Fatalf("sign token: %v", err)
		}
		return signed
	}

	const oid = "refresh/after-expiry"
	// Each connect is allowed this long, and the two connects run one after
	// the other. The original token has to still be valid when refresh is
	// sent, even if both opens use that full budget. exp is whole seconds,
	// so truncating first can shorten the lifetime by almost a second; the
	// extra five seconds covers that and the refresh itself.
	const openTimeout = 5 * time.Second
	const origLifetime = 2*openTimeout + 5*time.Second
	origExp := time.Now().Truncate(time.Second).Add(origLifetime)

	type stream struct {
		body      strings.Builder
		delivered chan struct{}
		once      sync.Once
		cancel    context.CancelFunc
		done      chan struct{}
	}

	openStream := func(sid string) *stream {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		s := &stream{delivered: make(chan struct{}), cancel: cancel, done: make(chan struct{})}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/connect", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Authorization", tokenString(sid, origExp))

		// The handler registers the connection before it sends the SSE
		// headers, so Do returning means the stream is registered.
		openTimer := time.AfterFunc(openTimeout, cancel)
		resp, err := client.Do(req)
		if !openTimer.Stop() {
			t.Fatalf("timed out waiting for stream %s to open", sid)
		}
		if err != nil {
			t.Fatalf("stream %s: %v", sid, err)
		}
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			t.Fatalf("stream %s rejected before the SSE stream opened: status=%d body=%q", sid, resp.StatusCode, body)
		}

		// body is only read after done is closed, so it needs no lock.
		go func() {
			defer close(s.done)
			defer resp.Body.Close()
			scanner := bufio.NewScanner(resp.Body)
			for scanner.Scan() {
				s.body.WriteString(scanner.Text() + "\n")
				if strings.Contains(scanner.Text(), oid) {
					s.once.Do(func() { close(s.delivered) })
				}
			}
		}()
		return s
	}

	streamA := openStream("sid-a")
	streamB := openStream("sid-b")

	newExp := time.Now().Add(time.Hour)

	// make request with header
	req, err := http.NewRequest(http.MethodGet, baseURL+"/access?reason=extend+stream+A", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", tokenString("sid-a", newExp))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	defer resp.Body.Close()

	// assert status code
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, resp.StatusCode)
	}

	// parse JSON body
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode refresh response: %v", err)
	}

	if body["connected"] != true {
		t.Errorf("expected connected=true, got %v", body["connected"])
	}
	if body["exp"] != float64(newExp.Unix()) {
		t.Errorf("expected exp=%d, got %v", newExp.Unix(), body["exp"])
	}

	// Stream B is never refreshed, so it must end with a token-expired error.
	select {
	case <-streamB.done:
	case <-time.After(time.Until(origExp) + 10*time.Second):
		t.Fatal("timed out waiting for stream B to expire")
	}
	bodyB := streamB.body.String()
	if !strings.Contains(bodyB, "event: error\n") {
		t.Errorf("expected stream B to end with an SSE error event, got %q", bodyB)
	}
	if !strings.Contains(bodyB, "JWS token expired") {
		t.Errorf("expected stream B token-expired message, got %q", bodyB)
	}

	// Stream B has expired, so the clock is past the original expiry. Stream A
	// must still be running.
	select {
	case <-streamA.done:
		t.Fatalf("stream A ended after its original token expired: %q", streamA.body.String())
	default:
	}

	server.BroadcastUpdate(0, oid, int32(42), st2138.ScopeMon)

	select {
	case <-streamA.delivered:
	case <-streamA.done:
		t.Fatal("stream A ended before receiving the broadcast")
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stream A to receive the broadcast")
	}

	// Reading the body while the reader goroutine is writing to it is a data
	// race, so disconnect the client and wait for the reader to return first.
	streamA.cancel()
	select {
	case <-streamA.done:
	case <-time.After(2 * time.Second):
		t.Fatal("stream A did not return after the client disconnected")
	}
	bodyA := streamA.body.String()
	if !strings.Contains(bodyA, oid) {
		t.Errorf("expected stream A body to contain the broadcast %q, got %q", oid, bodyA)
	}
	if strings.Contains(bodyA, "event: error") {
		t.Errorf("expected stream A to have no error event, got %q", bodyA)
	}
}
