package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"chaos-egg/internal/api"
	"chaos-egg/internal/config"
	"chaos-egg/internal/game"
	"chaos-egg/internal/logging"
	"chaos-egg/internal/middleware"
	"chaos-egg/internal/server"
	"chaos-egg/internal/store"
	"chaos-egg/internal/ws"

	"go.uber.org/zap"
)

const commandQueueSize = 256

func main() {
	os.Exit(run())
}

func run() int {
	appConfig, err := config.Load()
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "configuration error: %v\n", err)
		return 1
	}

	logger, err := logging.New(appConfig.Log)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "logger configuration error: %v\n", err)
		return 1
	}
	defer func() {
		_ = logger.Sync()
	}()

	ctx, stopSignals := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stopSignals()
	go func() {
		<-ctx.Done()
		stopSignals()
	}()

	if err := runApplication(ctx, appConfig, logger); err != nil {
		logger.Error("application stopped with an error", zap.Error(err))
		return 1
	}

	logger.Info("application stopped")
	return 0
}

func runApplication(
	ctx context.Context,
	appConfig config.Config,
	logger *zap.Logger,
) error {
	redisCtx, cancelRedisConnect := context.WithTimeout(
		ctx,
		appConfig.Redis.ConnectTimeout,
	)
	redisClient, err := store.NewRedisClient(redisCtx, store.RedisConfig{
		Address:      appConfig.Redis.Address,
		Password:     appConfig.Redis.Password,
		Database:     appConfig.Redis.Database,
		DialTimeout:  appConfig.Redis.DialTimeout,
		ReadTimeout:  appConfig.Redis.ReadTimeout,
		WriteTimeout: appConfig.Redis.WriteTimeout,
	})
	cancelRedisConnect()
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("connect to Redis: %w", err)
	}
	defer func() {
		if err := redisClient.Close(); err != nil {
			logger.Warn("Redis close failed", zap.Error(err))
		}
	}()
	if ctx.Err() != nil {
		return nil
	}

	repository := store.NewGameRepository(
		redisClient,
		appConfig.Redis.KeyPrefix,
	)
	gameService, err := game.NewService(repository)
	if err != nil {
		return fmt.Errorf("create game service: %w", err)
	}

	commands := make(chan game.Command, commandQueueSize)
	hub := ws.NewHub(commands, logger.Named("websocket"))
	eventEngine := game.NewEventEngine(
		hub,
		logging.ForGame(logger.Named("events")),
	)
	realtimeProcessor := game.NewRealtimeProcessor(
		gameService,
		hub,
		eventEngine,
		logging.ForGame(logger.Named("realtime")),
	)

	handler := buildHTTPHandler(
		appConfig,
		gameService,
		eventEngine,
		hub,
		func(checkCtx context.Context) error {
			return redisClient.Ping(checkCtx).Err()
		},
		logger,
	)

	httpServer, err := server.New(
		server.Config{
			Address:           appConfig.Server.Address,
			ReadHeaderTimeout: appConfig.Server.ReadHeaderTimeout,
			ReadTimeout:       appConfig.Server.ReadTimeout,
			WriteTimeout:      appConfig.Server.WriteTimeout,
			IdleTimeout:       appConfig.Server.IdleTimeout,
			ShutdownTimeout:   appConfig.Server.ShutdownTimeout,
			MaxHeaderBytes:    appConfig.Server.MaxHeaderBytes,
		},
		handler,
		logger.Named("http_server"),
	)
	if err != nil {
		return fmt.Errorf("create HTTP server: %w", err)
	}

	workerCtx, cancelWorkers := context.WithCancel(ctx)
	var workers sync.WaitGroup
	workers.Add(3)
	workers.Go(func() {
		game.RunRelay(workerCtx, repository, hub, logging.ForGame(logger.Named("relay")))
	})

	go func() {
		defer workers.Done()
		hub.Run(workerCtx)
	}()

	go func() {
		defer workers.Done()
		realtimeProcessor.Run(workerCtx, commands)
	}()

	go func() {
		defer workers.Done()
		eventEngine.Run(workerCtx)
	}()

	serverErr := httpServer.Run(workerCtx)
	cancelWorkers()

	workersErr := waitForWorkers(
		&workers,
		appConfig.Server.ShutdownTimeout,
	)

	return errors.Join(serverErr, workersErr)
}

func buildHTTPHandler(
	appConfig config.Config,
	gameService *game.Service,
	eventEngine *game.EventEngine,
	hub *ws.Hub,
	readiness api.ReadinessCheck,
	logger *zap.Logger,
) http.Handler {
	apiHandlers := api.NewHandlers(
		gameService,
		eventEngine,
		hub,
		logger.Named("api"),
	)
	healthHandler := api.NewHealthHandler(
		readiness,
		appConfig.HTTP.HealthCheckTimeout,
	)

	routes := func(defaults []string) http.Handler {
		httpOrigins := appConfig.HTTP.AllowedOrigins
		if httpOrigins == nil {
			httpOrigins = defaults
		}
		wsOrigins := appConfig.WebSocket.AllowedOrigins
		if wsOrigins == nil {
			wsOrigins = defaults
		}

		mux := http.NewServeMux()
		apiHandlers.RegisterRoutes(mux)
		healthHandler.RegisterRoutes(mux)
		mux.Handle("GET /ws", ws.Handler(hub, ws.HandlerConfig{AllowedOrigins: wsOrigins}))
		return middleware.CORS(httpOrigins)(mux)
	}

	// Trust the published frontend only on its own API host. An explicit
	// origin list replaces the corresponding default on either host.
	const demoAPI = "fxqp9ejzpxp0l6zld2wc5xpe.95.79.101.227.sslip.io"
	const demoUI = "http://l8s0w4sgc0kckows848w4co4.95.79.101.227.sslip.io"
	standard := routes([]string{"http://localhost:3000", "http://127.0.0.1:3000"})
	demo := routes([]string{demoUI})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(strings.TrimSuffix(r.Host, ":80"), demoAPI) {
			demo.ServeHTTP(w, r)
			return
		}
		standard.ServeHTTP(w, r)
	})

	return middleware.Chain(
		handler,
		middleware.RequestID(),
		middleware.RequestLogger(logger.Named("http")),
		middleware.Recovery(logger.Named("http")),
	)
}

func waitForWorkers(
	workers *sync.WaitGroup,
	timeout time.Duration,
) error {
	done := make(chan struct{})
	go func() {
		defer close(done)
		workers.Wait()
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-done:
		return nil
	case <-timer.C:
		return fmt.Errorf(
			"background workers did not stop within %s",
			timeout,
		)
	}
}
