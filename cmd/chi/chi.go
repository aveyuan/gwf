package main

import (
	"log/slog"
	"net/http"
	"os"

	"github.com/aveyuan/gwf"
	"github.com/go-chi/chi/v5"
)

func main() {
	logger := slog.Default()
	restartChan := make(chan struct{}, 1)
	closeFunc := func() {
		logger.Info("关闭资源1")
		logger.Info("关闭资源2")
	}

	r := chi.NewRouter()
	r.Get("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("welcome"))
	})
	r.Get("/restart", func(w http.ResponseWriter, r *http.Request) {
		select {
		case restartChan <- struct{}{}:
		default:
		}
		_, _ = w.Write([]byte("restarting"))
	})

	server := gwf.NewHttpServer(&http.Server{
		Addr:    ":8081",
		Handler: r,
	}, gwf.WithCloseFunc(closeFunc), gwf.WithLogger(logger), gwf.WithRestartChan(restartChan))

	if err := server.Start(); err != nil {
		logger.Error("服务运行失败", "error", err)
		os.Exit(1)
	}
}
