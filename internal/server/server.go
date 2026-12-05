// Package server runs the public Fibonacci HTTP API and internal admin/metrics HTTP servers.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"

	"github.com/sdlarsen/fibonacci/internal/auth"
	"github.com/sdlarsen/fibonacci/internal/config"
	"github.com/sdlarsen/fibonacci/internal/metrics"
)

const maxHeaderBytes = 1 << 16 // 64 KiB

// Server manages both the public API HTTP server and the internal admin/metrics server.
type Server struct {
	cfg         config.Config
	logger      *slog.Logger
	metrics     *metrics.Metrics
	apiServer   *http.Server
	adminServer *http.Server
	ready       atomic.Bool
}

// New constructs a configured Server ready to bind listeners via Run or Serve.
func New(cfg config.Config, logger *slog.Logger, m *metrics.Metrics) *Server {
	s := &Server{
		cfg:     cfg,
		logger:  logger,
		metrics: m,
	}

	apiMux := http.NewServeMux()
	apiMux.HandleFunc("GET /api/v1/fibonacci/{n}", s.handleFibonacci)

	authMiddleware := auth.NewMiddleware(auth.Options{
		Disabled:       cfg.AuthDisabled,
		TrustedProxies: cfg.TrustedProxyCIDRs,
		UserHeader:     cfg.UserHeader,
		GroupsHeader:   cfg.GroupsHeader,
		AdminRole:      cfg.AdminRole,
		OnReject:       s.handleAuthReject,
	})

	apiHandler := requestIDMiddleware(
		securityHeadersMiddleware(
			s.recoveryMiddleware(
				s.observabilityMiddleware(
					authMiddleware(apiMux),
				),
			),
		),
	)

	adminMux := http.NewServeMux()
	adminMux.Handle("GET /metrics", m.Handler())
	adminMux.HandleFunc("GET /healthz", s.handleHealthz)
	adminMux.HandleFunc("GET /readyz", s.handleReadyz)

	s.apiServer = &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           apiHandler,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}

	s.adminServer = &http.Server{
		Addr:              cfg.MetricsAddr,
		Handler:           securityHeadersMiddleware(adminMux),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}

	return s
}

// Run binds TCP listeners on the configured addresses and serves until ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	lc := net.ListenConfig{}
	apiLn, err := lc.Listen(ctx, "tcp", s.cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen API %q: %w", s.cfg.ListenAddr, err)
	}

	adminLn, err := lc.Listen(ctx, "tcp", s.cfg.MetricsAddr)
	if err != nil {
		_ = apiLn.Close()
		return fmt.Errorf("listen admin %q: %w", s.cfg.MetricsAddr, err)
	}

	return s.Serve(ctx, apiLn, adminLn)
}

// Serve runs both HTTP servers on pre-bound listeners and gracefully drains on ctx cancellation.
func (s *Server) Serve(ctx context.Context, apiLn, adminLn net.Listener) error {
	errCh := make(chan error, 2)

	s.ready.Store(true)
	s.logger.Info("servers started",
		"api_addr", apiLn.Addr().String(),
		"admin_addr", adminLn.Addr().String(),
		"auth_disabled", s.cfg.AuthDisabled,
		"default_max_n", s.cfg.DefaultMaxN,
		"admin_max_n", s.cfg.AdminMaxN,
	)

	go func() {
		if err := s.apiServer.Serve(apiLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("api server: %w", err)
			return
		}
		errCh <- nil
	}()

	go func() {
		if err := s.adminServer.Serve(adminLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("admin server: %w", err)
			return
		}
		errCh <- nil
	}()

	var serveErr error
	select {
	case <-ctx.Done():
		s.logger.Info("shutdown signal received, draining connections")
	case err := <-errCh:
		if err != nil {
			serveErr = err
		}
	}

	s.ready.Store(false)

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.cfg.ShutdownTimeout)
	defer cancel()

	// Drain public API traffic before shutting down /metrics and probes.
	if err := s.apiServer.Shutdown(shutdownCtx); err != nil && serveErr == nil {
		serveErr = fmt.Errorf("shutdown api server: %w", err)
	}
	if err := s.adminServer.Shutdown(shutdownCtx); err != nil && serveErr == nil {
		serveErr = fmt.Errorf("shutdown admin server: %w", err)
	}

	return serveErr
}
