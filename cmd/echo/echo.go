package main

import (
	"log/slog"
	"net/http"
	"os"

	"github.com/aveyuan/gwf"
	"github.com/labstack/echo/v4"
)

func main() {
	logger := slog.Default()
	restartChan := make(chan struct{}, 1)
	closeFunc := func() {
		logger.Info("关闭资源1")
		logger.Info("关闭资源2")
	}

	r := echo.New()
	r.GET("/", func(c echo.Context) error {
		return c.JSON(http.StatusOK, echo.Map{
			"message": "pong",
		})
	})
	r.GET("/restart", func(c echo.Context) error {
		select {
		case restartChan <- struct{}{}:
		default:
		}
		return c.JSON(http.StatusOK, echo.Map{
			"message": "restarting",
		})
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
