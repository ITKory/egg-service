package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"go.uber.org/zap"
)

type Config struct {
	Address           string
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	ShutdownTimeout   time.Duration
	MaxHeaderBytes    int
}

type Server struct {
	httpServer      *http.Server
	shutdownTimeout time.Duration
	logger          *zap.Logger
}

func New(
	config Config,
	handler http.Handler,
	logger *zap.Logger,
) (*Server, error) {
	if config.Address == "" {
		return nil, errors.New("server address is required")
	}
	if handler == nil {
		return nil, errors.New("HTTP handler is required")
	}
	if config.ShutdownTimeout <= 0 {
		return nil, errors.New("server shutdown timeout must be positive")
	}
	if config.ReadHeaderTimeout <= 0 ||
		config.ReadTimeout <= 0 ||
		config.WriteTimeout <= 0 ||
		config.IdleTimeout <= 0 {
		return nil, errors.New("HTTP timeouts must be positive")
	}
	if config.MaxHeaderBytes <= 0 {
		return nil, errors.New("maximum HTTP header size must be positive")
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	netHTTPLogger, err := zap.NewStdLogAt(
		logger.Named("net_http"),
		zap.ErrorLevel,
	)
	if err != nil {
		return nil, fmt.Errorf("create net/http logger: %w", err)
	}

	return &Server{
		httpServer: &http.Server{
			Addr:              config.Address,
			Handler:           handler,
			ReadHeaderTimeout: config.ReadHeaderTimeout,
			ReadTimeout:       config.ReadTimeout,
			WriteTimeout:      config.WriteTimeout,
			IdleTimeout:       config.IdleTimeout,
			MaxHeaderBytes:    config.MaxHeaderBytes,
			ErrorLog:          netHTTPLogger,
		},
		shutdownTimeout: config.ShutdownTimeout,
		logger:          logger,
	}, nil
}

func (s *Server) Run(ctx context.Context) error {
	if ctx.Err() != nil {
		return nil
	}

	listener, err := net.Listen("tcp", s.httpServer.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", s.httpServer.Addr, err)
	}

	s.httpServer.BaseContext = func(net.Listener) context.Context {
		return ctx
	}

	s.logger.Info(
		"HTTP server started",
		zap.String("address", listener.Addr().String()),
	)

	serveErrors := make(chan error, 1)
	go func() {
		serveErrors <- s.httpServer.Serve(listener)
	}()

	select {
	case err := <-serveErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return errors.Join(
			fmt.Errorf("serve HTTP: %w", err),
			wrapError(
				"close HTTP connections after serve failure",
				s.httpServer.Close(),
			),
		)

	case <-ctx.Done():
		s.logger.Info("HTTP server stopping")
	}

	shutdownCtx, cancel := context.WithTimeout(
		context.Background(),
		s.shutdownTimeout,
	)
	defer cancel()

	shutdownErr := s.httpServer.Shutdown(shutdownCtx)
	var closeErr error
	if shutdownErr != nil {
		closeErr = s.httpServer.Close()
	}

	serveErr := <-serveErrors
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}

	if shutdownErr == nil && closeErr == nil && serveErr == nil {
		s.logger.Info("HTTP server stopped")
		return nil
	}

	return errors.Join(
		wrapError("gracefully shut down HTTP server", shutdownErr),
		wrapError("force close HTTP server", closeErr),
		wrapError("serve HTTP", serveErr),
	)
}

func wrapError(operation string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, err)
}
