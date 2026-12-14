//go:build integration

// Editor support needs go.buildTags "integration", set in .devcontainer/go/devcontainer.json.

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
	"errors"
	"net"
	"syscall"
	"testing"
	"time"

	"github.com/rossvideo/catena/sdks/go/pkg/catena"
)

// newServer returns a catena server and shuts it down, bounded, when the test ends.
func newServer(t *testing.T, serverOpts catena.ServerOptions) catena.Server {
	t.Helper()

	server, err := catena.NewServer(serverOpts)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(ctx)
	})
	return server
}

// registerOnFreePort registers the transport created by newTransport on a
// free port and returns the port. Transports bind during RegisterTransport, so if the
// port is taken between reservation and binding, registration fails and is retried
// up to maxAttempts number of times
func registerOnFreePort(t *testing.T, server catena.Server, newTransport func(port int) catena.Transport) int {
	t.Helper()

	const maxAttempts = 5
	for attempt := 1; ; attempt++ {
		lis, err := net.Listen("tcp", ":0")
		if err != nil {
			t.Fatalf("reserve port: %v", err)
		}
		port := lis.Addr().(*net.TCPAddr).Port
		lis.Close()

		err = server.RegisterTransport(newTransport(port))
		if err == nil {
			return port
		}
		if !errors.Is(err, syscall.EADDRINUSE) || attempt == maxAttempts {
			t.Fatalf("RegisterTransport on port %d: %v", port, err)
		}
	}
}
