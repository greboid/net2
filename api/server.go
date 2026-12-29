package api

import (
	"context"
	"errors"
	"fmt"
	"github.com/greboid/net2/net2"
	"log/slog"
	"net"
	"net/http"
	"time"
)

type Server struct {
	Server *http.Server
	Sites  *net2.SiteManager
	listen func(network, address string) (net.Listener, error)
}

func (s *Server) Init(port int, handler http.Handler) {
	s.Server = &http.Server{
		Addr:    fmt.Sprintf("0.0.0.0:%d", port),
		Handler: handler,
	}
}

func (s *Server) Run(ctx context.Context) error {
	if s.Server == nil {
		return fmt.Errorf("server must be initialised")
	}
	listen := s.listen
	if listen == nil {
		listen = net.Listen
	}
	listener, err := listen("tcp", s.Server.Addr)
	if err != nil {
		return err
	}
	served := make(chan error, 1)
	go func() {
		served <- s.Server.Serve(listener)
	}()
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err = s.Server.Shutdown(shutdownCtx)
	slog.Debug("Server shutdown", "error", err)
	if serveErr := <-served; !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	return err
}
