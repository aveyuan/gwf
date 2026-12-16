package gwf

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"sync"
	"syscall"
	"time"
)

const defaultShutdownTimeout = 5 * time.Second

// HttpServer wraps an *http.Server with graceful shutdown and process restart support.
type HttpServer struct {
	server          *http.Server
	restartChan     <-chan struct{}
	logger          *slog.Logger
	closeFunc       func()
	shutdownTimeout time.Duration
	signals         []os.Signal
	certFile        string
	keyFile         string

	stopOnce    sync.Once
	stopErr     error
	restartFunc func() error
}

// Option configures an HttpServer.
type Option func(*HttpServer)

// WithLogger sets a custom slog.Logger. Passing nil is ignored.
func WithLogger(logger *slog.Logger) Option {
	return func(srv *HttpServer) {
		if logger != nil {
			srv.logger = logger
		}
	}
}

// WithRestartChan sets a channel that triggers graceful shutdown and process restart
// when a value is received.
func WithRestartChan(ch chan struct{}) Option {
	return func(srv *HttpServer) {
		srv.restartChan = ch
	}
}

// WithCloseFunc sets a cleanup callback invoked after the HTTP server has stopped.
func WithCloseFunc(closeFunc func()) Option {
	return func(srv *HttpServer) {
		srv.closeFunc = closeFunc
	}
}

// WithShutdownTimeout sets the maximum duration to wait for active connections
// to finish during graceful shutdown. Non-positive durations are ignored.
func WithShutdownTimeout(timeout time.Duration) Option {
	return func(srv *HttpServer) {
		if timeout > 0 {
			srv.shutdownTimeout = timeout
		}
	}
}

// WithSignals sets the OS signals that trigger graceful shutdown in Start.
// Passing no signals is ignored.
func WithSignals(signals ...os.Signal) Option {
	return func(srv *HttpServer) {
		if len(signals) > 0 {
			srv.signals = append([]os.Signal(nil), signals...)
		}
	}
}

// WithTLS enables HTTPS using the given certificate and key files.
func WithTLS(certFile, keyFile string) Option {
	return func(srv *HttpServer) {
		srv.certFile = certFile
		srv.keyFile = keyFile
	}
}

// NewHttpServer creates a new HttpServer wrapping the provided *http.Server.
func NewHttpServer(server *http.Server, options ...Option) *HttpServer {
	srv := &HttpServer{
		server:          server,
		logger:          slog.Default(),
		shutdownTimeout: defaultShutdownTimeout,
		signals:         []os.Signal{syscall.SIGINT, syscall.SIGTERM},
	}
	srv.restartFunc = srv.Restart

	for _, opt := range options {
		if opt != nil {
			opt(srv)
		}
	}

	return srv
}

// Start starts the HTTP server and blocks until a termination signal is received,
// a restart is triggered, or the server exits with an error.
func (s *HttpServer) Start() error {
	ctx, stop := signal.NotifyContext(context.Background(), s.signals...)
	defer stop()
	return s.StartContext(ctx)
}

// StartContext starts the HTTP server and blocks until ctx is canceled,
// a restart is triggered, or the server exits with an error.
func (s *HttpServer) StartContext(ctx context.Context) error {
	if s.server == nil {
		return errors.New("gwf: http.Server is nil")
	}

	useTLS := s.certFile != "" || s.keyFile != ""
	addr := s.server.Addr
	if addr == "" {
		if useTLS {
			addr = ":https"
		} else {
			addr = ":http"
		}
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.logger.Error("服务监听失败", "addr", addr, "error", err)
		return err
	}

	errCh := make(chan error, 1)
	go func() {
		var serveErr error
		if useTLS {
			serveErr = s.server.ServeTLS(ln, s.certFile, s.keyFile)
		} else {
			serveErr = s.server.Serve(ln)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
			return
		}
		errCh <- nil
	}()

	s.logger.Info("服务启动完成", "addr", ln.Addr().String())

	restartCh := s.restartChan
	for {
		select {
		case serveErr := <-errCh:
			if serveErr != nil {
				s.logger.Error("服务异常退出", "error", serveErr)
				_ = s.stop()
				return serveErr
			}
			stopErr := s.stop()
			s.logger.Info("服务关闭完成")
			return stopErr

		case <-ctx.Done():
			stopErr := s.stop()
			<-errCh
			s.logger.Info("服务关闭完成")
			return stopErr

		case _, ok := <-restartCh:
			if !ok {
				restartCh = nil
				continue
			}
			s.logger.Info("收到重启信号")
			_ = s.stop()
			<-errCh
			if err := s.restartFunc(); err != nil {
				s.logger.Error("重启失败", "error", err)
				return err
			}
			return nil
		}
	}
}

// Stop gracefully shuts down the HTTP server and runs the configured close callback.
// It is safe to call multiple times.
func (s *HttpServer) Stop() error {
	return s.stop()
}

func (s *HttpServer) stop() error {
	s.stopOnce.Do(func() {
		if s.server == nil {
			return
		}
		s.logger.Info("关闭服务中...")
		ctx, cancel := context.WithTimeout(context.Background(), s.shutdownTimeout)
		defer cancel()

		if err := s.server.Shutdown(ctx); err != nil {
			s.logger.Error("正常关闭失败，进行强制关闭", "error", err)
			if closeErr := s.server.Close(); closeErr != nil {
				s.logger.Error("强制关闭失败", "error", closeErr)
				s.stopErr = errors.Join(err, closeErr)
			} else {
				s.stopErr = err
			}
		}

		if s.closeFunc != nil {
			s.logger.Info("开始关闭资源...")
			s.closeFunc()
		}
	})
	return s.stopErr
}

// Restart replaces the current process with a new instance of the same executable.
func (s *HttpServer) Restart() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}

	args := os.Args
	env := os.Environ()
	// Windows does not support exec syscall.
	if runtime.GOOS == "windows" {
		cmd := exec.Command(self, args[1:]...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.Stdin = os.Stdin
		cmd.Env = env
		if err := cmd.Start(); err != nil {
			return err
		}
		os.Exit(0)
	}
	return syscall.Exec(self, args, env)
}
