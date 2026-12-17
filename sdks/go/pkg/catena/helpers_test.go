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
 * @brief Shared test helpers for the catena package tests.
 * @file helpers_test.go
 * @copyright Copyright © 2026 Ross Video Ltd
 */

package catena

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func assertContextDeadlineWithin(t *testing.T, ctx context.Context, maxWait time.Duration) {
	t.Helper()

	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("expected shutdown context with deadline")
	}

	remaining := time.Until(deadline)
	if remaining <= 0 {
		t.Fatalf("expected shutdown context deadline in the future, got %v", remaining)
	}
	if remaining > maxWait+250*time.Millisecond {
		t.Fatalf("expected shutdown deadline within %v, got %v remaining", maxWait, remaining)
	}
}

// assertContextDone fails if ctx is not done within a short timeout. When
// wantErr is non-nil it also checks that ctx.Err() matches it.
func assertContextDone(t *testing.T, ctx context.Context, wantErr error) {
	t.Helper()
	select {
	case <-ctx.Done():
		if wantErr != nil && !errors.Is(ctx.Err(), wantErr) {
			t.Errorf("expected context error %v, got %v", wantErr, ctx.Err())
		}
	case <-time.After(time.Second):
		t.Fatal("expected context to be done, but it was not")
	}
}

// assertContextNotDone fails if ctx is already done.
func assertContextNotDone(t *testing.T, ctx context.Context) {
	t.Helper()
	select {
	case <-ctx.Done():
		t.Fatalf("expected context to not be done, but it was (err %v)", ctx.Err())
	default:
	}
}

// runConcurrently releases every function at the same moment and waits for all of them,
// failing the test if they have not all returned within 2 seconds.
func runConcurrently(t *testing.T, funcs ...func()) {
	t.Helper()

	var ready, done sync.WaitGroup
	start := make(chan struct{})
	ready.Add(len(funcs))
	done.Add(len(funcs))

	for _, fn := range funcs {
		go func(fn func()) {
			defer done.Done()
			ready.Done()
			<-start
			fn()
		}(fn)
	}

	ready.Wait()
	close(start)

	finished := make(chan struct{})
	go func() {
		done.Wait()
		close(finished)
	}()

	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("concurrent functions did not return")
	}
}
