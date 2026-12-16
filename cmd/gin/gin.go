package main

import (
	"log/slog"
	"net/http"
	"os"

	"github.com/aveyuan/gwf"
	"github.com/gin-gonic/gin"
)

func main() {
	// 定义自定义实现的 logger
	logger := slog.Default()
	// 定义一个带缓冲的重启通道，避免并发请求阻塞平滑关闭
	restartChan := make(chan struct{}, 1)
	// 定义 http 停止后需要关闭的资源，例如 db 等，主动退出
	closeFunc := func() {
		logger.Info("关闭资源1")
		logger.Info("关闭资源2")
	}

	r := gin.Default()
	r.GET("/", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"message": "pong",
		})
	})

	r.GET("/restart", func(c *gin.Context) {
		// 非阻塞向重启通道发送信号，通知 gwf 框架进行重启
		select {
		case restartChan <- struct{}{}:
		default:
		}

		c.JSON(http.StatusOK, gin.H{
			"message": "restarting",
		})
	})

	// 使用 gwf.NewHttpServer 创建一个新的 HTTP 服务器实例
	server := gwf.NewHttpServer(&http.Server{
		Addr:    ":8081",
		Handler: r,
	}, gwf.WithCloseFunc(closeFunc), gwf.WithLogger(logger), gwf.WithRestartChan(restartChan))

	// 启动 HTTP 服务器
	if err := server.Start(); err != nil {
		logger.Error("服务运行失败", "error", err)
		os.Exit(1)
	}
}
