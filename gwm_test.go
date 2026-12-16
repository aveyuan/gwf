package gwf

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestNewHttpServer_OptionsSafety(t *testing.T) {
	srv := NewHttpServer(
		&http.Server{Addr: "127.0.0.1:0"},
		nil,
		WithLogger(nil),
		WithShutdownTimeout(0),
		WithShutdownTimeout(-time.Second),
		WithSignals(),
	)

	if srv.logger == nil {
		t.Fatal("expected default logger when WithLogger(nil) is passed")
	}
	if srv.shutdownTimeout != defaultShutdownTimeout {
		t.Fatalf("expected default shutdown timeout %v, got %v", defaultShutdownTimeout, srv.shutdownTimeout)
	}
	if len(srv.signals) == 0 {
		t.Fatal("expected default signals when WithSignals() is empty")
	}
}

func TestStartContext_NilServer(t *testing.T) {
	srv := NewHttpServer(nil, WithLogger(discardLogger()))
	if err := srv.StartContext(context.Background()); err == nil {
		t.Fatal("expected error when http.Server is nil")
	}
}

func TestStartContext_PortInUse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	defer ln.Close()

	srv := NewHttpServer(
		&http.Server{Addr: ln.Addr().String()},
		WithLogger(discardLogger()),
	)

	err = srv.StartContext(context.Background())
	if err == nil {
		t.Fatal("expected error when port is already in use")
	}
}

func TestStartContext_GracefulShutdownAndCloseFunc(t *testing.T) {
	var closeCalls atomic.Int32
	inFlightStarted := make(chan struct{})
	releaseRequest := make(chan struct{})

	mux := http.NewServeMux()
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		close(inFlightStarted)
		<-releaseRequest
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("done"))
	})

	// Reserve a free port briefly to know where to send the request.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to reserve port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	srv := NewHttpServer(
		&http.Server{Addr: addr, Handler: mux},
		WithLogger(discardLogger()),
		WithShutdownTimeout(2*time.Second),
		WithCloseFunc(func() {
			closeCalls.Add(1)
		}),
	)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.StartContext(ctx)
	}()

	// Wait until server is accepting connections by sending the /slow request.
	respCh := make(chan *http.Response, 1)
	reqErrCh := make(chan error, 1)
	go func() {
		var resp *http.Response
		var reqErr error
		for range 20 {
			resp, reqErr = http.Get("http://" + addr + "/slow")
			if reqErr == nil {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if reqErr != nil {
			reqErrCh <- reqErr
			return
		}
		respCh <- resp
	}()

	select {
	case <-inFlightStarted:
	case err := <-reqErrCh:
		t.Fatalf("request failed: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for request to reach handler")
	}

	// Trigger graceful shutdown while /slow is still in flight.
	cancel()
	// Also call Stop() concurrently to verify idempotency.
	go func() {
		_ = srv.Stop()
	}()

	time.Sleep(50 * time.Millisecond)
	close(releaseRequest)

	select {
	case resp := <-respCh:
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || string(body) != "done" {
			t.Fatalf("unexpected response: status=%d body=%q", resp.StatusCode, string(body))
		}
	case err := <-reqErrCh:
		t.Fatalf("in-flight request should succeed during graceful shutdown, got: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for response")
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil error on graceful shutdown, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for StartContext to return")
	}

	if got := closeCalls.Load(); got != 1 {
		t.Fatalf("expected closeFunc to be called exactly once, got %d", got)
	}
}

func TestStartContext_ShutdownTimeoutForceClose(t *testing.T) {
	inFlightStarted := make(chan struct{})
	blockForever := make(chan struct{})
	defer close(blockForever)

	mux := http.NewServeMux()
	mux.HandleFunc("/hang", func(w http.ResponseWriter, r *http.Request) {
		close(inFlightStarted)
		<-blockForever
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to reserve port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	var closeCalled atomic.Bool
	srv := NewHttpServer(
		&http.Server{Addr: addr, Handler: mux},
		WithLogger(discardLogger()),
		WithShutdownTimeout(80*time.Millisecond),
		WithCloseFunc(func() {
			closeCalled.Store(true)
		}),
	)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.StartContext(ctx)
	}()

	go func() {
		for range 20 {
			resp, reqErr := http.Get("http://" + addr + "/hang")
			if reqErr == nil {
				_ = resp.Body.Close()
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
	}()

	select {
	case <-inFlightStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for hanging request")
	}

	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded on forced close, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for forced shutdown")
	}

	if !closeCalled.Load() {
		t.Fatal("expected closeFunc to run even after forced shutdown")
	}
}

func TestStartContext_RestartChan(t *testing.T) {
	restartCh := make(chan struct{}, 1)
	var closeCalls atomic.Int32
	var restartCalls atomic.Int32
	expectedErr := errors.New("mock restart error")

	srv := NewHttpServer(
		&http.Server{Addr: "127.0.0.1:0"},
		WithLogger(discardLogger()),
		WithRestartChan(restartCh),
		WithCloseFunc(func() {
			closeCalls.Add(1)
		}),
	)
	srv.restartFunc = func() error {
		restartCalls.Add(1)
		return expectedErr
	}

	done := make(chan error, 1)
	go func() {
		done <- srv.StartContext(context.Background())
	}()

	time.Sleep(30 * time.Millisecond)
	restartCh <- struct{}{}

	select {
	case err := <-done:
		if !errors.Is(err, expectedErr) {
			t.Fatalf("expected %v, got %v", expectedErr, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for restart flow to return")
	}

	if closeCalls.Load() != 1 {
		t.Fatalf("expected closeFunc to be called once, got %d", closeCalls.Load())
	}
	if restartCalls.Load() != 1 {
		t.Fatalf("expected restartFunc to be called once, got %d", restartCalls.Load())
	}
}

func TestStartContext_ClosedRestartChanDoesNotRestart(t *testing.T) {
	restartCh := make(chan struct{})
	var restartCalled atomic.Bool

	srv := NewHttpServer(
		&http.Server{Addr: "127.0.0.1:0"},
		WithLogger(discardLogger()),
		WithRestartChan(restartCh),
	)
	srv.restartFunc = func() error {
		restartCalled.Store(true)
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.StartContext(ctx)
	}()

	time.Sleep(30 * time.Millisecond)
	close(restartCh)
	time.Sleep(30 * time.Millisecond)

	if restartCalled.Load() {
		t.Fatal("closing restartChan should not trigger restart")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for shutdown after closing restartChan")
	}
}
