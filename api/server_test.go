package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"testing"
)

type pipeListener struct {
	conns     chan net.Conn
	closed    chan struct{}
	closeOnce sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), closed: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
}

func (l *pipeListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	server, client := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-l.closed:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestRunWithoutInit(t *testing.T) {
	server := &Server{}
	if err := server.Run(t.Context()); err == nil {
		t.Fatal("expected Run to fail before Init, got nil")
	}
}

func TestServerRunServesUntilContextCancelled(t *testing.T) {
	listener := newPipeListener()
	server := &Server{
		listen: func(_, _ string) (net.Listener, error) { return listener, nil },
	}
	server.Init(8080, newTestRoutes(t))

	ctx, cancel := context.WithCancel(t.Context())
	runErr := make(chan error, 1)
	go func() {
		runErr <- server.Run(ctx)
	}()

	client := &http.Client{Transport: &http.Transport{DialContext: listener.dial}}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://net2.test/api/v1/", nil)
	if err != nil {
		t.Fatalf("unable to build request: %v", err)
	}
	resp, err := client.Do(request)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	cancel()
	if err := <-runErr; err != nil {
		t.Fatalf("expected clean shutdown, got %v", err)
	}
}

func TestServerRunReturnsListenError(t *testing.T) {
	listenErr := errors.New("address already in use")
	server := &Server{
		listen: func(_, _ string) (net.Listener, error) { return nil, listenErr },
	}
	server.Init(8080, http.NewServeMux())
	if err := server.Run(t.Context()); !errors.Is(err, listenErr) {
		t.Fatalf("expected listen error, got %v", err)
	}
}

func TestServerRunListensOnConfiguredAddress(t *testing.T) {
	var gotNetwork, gotAddress string
	server := &Server{
		listen: func(network, address string) (net.Listener, error) {
			gotNetwork, gotAddress = network, address
			return nil, errors.New("stop")
		},
	}
	server.Init(1234, http.NewServeMux())
	_ = server.Run(t.Context())
	if gotNetwork != "tcp" || gotAddress != "0.0.0.0:1234" {
		t.Errorf("expected tcp 0.0.0.0:1234, got %s %s", gotNetwork, gotAddress)
	}
}
