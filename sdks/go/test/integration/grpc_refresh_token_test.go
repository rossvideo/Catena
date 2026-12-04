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
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/rossvideo/catena/sdks/go/pkg/catena"
	"github.com/rossvideo/catena/sdks/go/pkg/protos"
	"github.com/rossvideo/catena/sdks/go/pkg/protos/rpc"
	"github.com/rossvideo/catena/sdks/go/pkg/st2138"
	catenagrpc "github.com/rossvideo/catena/sdks/go/pkg/transports/grpc"
)

// End to end over a real server. Two Connect streams open with tokens that share a short expiry
// and only stream A is refreshed. Stream B ends with a token-expired error. Stream A outlives the
// original expiry and still receives broadcast updates.
func TestGRPC_RefreshToken(t *testing.T) {

	ctx := context.Background()

	// Serve a gRPC transport on a free port with an authz-enabled catena server behind it.
	server := newServer(t, catena.ServerOptions{
		AuthzEnabled: true,
		JwtOptions: catena.JwtValidationOptions{
			InsecureSkipSignatureValidation: true,
		},
	})
	port := registerOnFreePort(t, server, func(port int) catena.Transport {
		opts := catenagrpc.DefaultOptions()
		opts.Port = port
		return catenagrpc.NewTransport(opts)
	})

	conn, err := grpc.NewClient(fmt.Sprintf("127.0.0.1:%d", port), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	client := rpc.NewCatenaServiceClient(conn)

	// Both streams share the same short expiry. exp is whole seconds, so
	// truncating first gives a lifetime in (4s, 5s].
	const origLifetime = 5 * time.Second
	origExp := time.Now().Truncate(time.Second).Add(origLifetime)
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

	type streamEvents struct {
		updates chan *protos.PushUpdates
		errCh   chan error
	}
	// openStream opens a Connect stream for the session and forwards whatever
	// it receives, including the error that ends it, to the returned channels.
	openStream := func(sid string) *streamEvents {
		streamCtx, cancel := context.WithCancel(metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", tokenString(sid, origExp))))
		t.Cleanup(cancel)
		stream, err := client.Connect(streamCtx, &protos.ConnectPayload{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		events := &streamEvents{updates: make(chan *protos.PushUpdates, 16), errCh: make(chan error, 1)}
		go func() {
			for {
				msg, recvErr := stream.Recv()
				if recvErr != nil {
					events.errCh <- recvErr
					return
				}
				events.updates <- msg
			}
		}()
		return events
	}

	streamA := openStream("sid-a")
	streamB := openStream("sid-b")

	// Let both Connect calls register before refreshing.
	registerDeadline := time.Now().Add(2 * time.Second)
	for server.ConnectionCount() < 2 {
		if time.Now().After(registerDeadline) {
			t.Fatalf("streams did not register: %d connected", server.ConnectionCount())
		}
		time.Sleep(time.Millisecond)
	}

	newExp := time.Now().Add(time.Hour)
	refreshCtx, cancelRefresh := context.WithTimeout(ctx, 2*time.Second)
	defer cancelRefresh()
	refreshCtx = metadata.NewOutgoingContext(refreshCtx, metadata.Pairs("authorization", tokenString("sid-a", newExp)))
	resp, err := client.RefreshToken(refreshCtx, &protos.RefreshTokenPayload{Reason: "extend stream A"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !resp.GetConnected() {
		t.Error("expected connected true")
	}
	if resp.GetExp() != uint64(newExp.Unix()) {
		t.Errorf("expected exp %d, got %d", newExp.Unix(), resp.GetExp())
	}

	// Stream B is never refreshed, so it must end with a token-expired error.
	select {
	case recvErr := <-streamB.errCh:
		st, ok := status.FromError(recvErr)
		if !ok {
			t.Fatalf("expected gRPC status error, got %v", recvErr)
		}
		if st.Code() != codes.Unauthenticated {
			t.Errorf("expected Unauthenticated code, got %v", st.Code())
		}
		if st.Message() != "JWS token expired" {
			t.Errorf("expected message %q, got %q", "JWS token expired", st.Message())
		}
	case <-time.After(time.Until(origExp) + 10*time.Second):
		t.Fatal("timed out waiting for stream B to expire")
	}

	// Stream A got refreshed; the clock is already past its original expiry.
	select {
	case recvErr := <-streamA.errCh:
		t.Fatalf("stream A ended after its original token expired: %v", recvErr)
	default:
	}

	const oid = "refresh/after-expiry"
	server.BroadcastUpdate(0, oid, int32(42), st2138.ScopeMon)

	// Wait for the broadcast to reach stream A
	// Skips any message that is not the broadcast
	deadline := time.After(2 * time.Second)
	for {
		select {
		case msg := <-streamA.updates:
			if msg.GetValue().GetOid() != oid {
				continue
			}
			if msg.GetSlot() != 0 {
				t.Errorf("expected slot 0, got %d", msg.GetSlot())
			}
			if got := msg.GetValue().GetValue().GetInt32Value(); got != 42 {
				t.Errorf("expected int32 value 42, got %d", got)
			}
			return
		case recvErr := <-streamA.errCh:
			t.Fatalf("stream A ended before receiving the broadcast: %v", recvErr)
		case <-deadline:
			t.Fatal("timed out waiting for stream A to receive the broadcast")
		}
	}
}
