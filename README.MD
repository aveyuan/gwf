<h1 align="center" style="font-size: 40px">GWF (Go Web Fly)</h1>

优雅地启动、关闭与重启的 `Golang Web` 实现。零外部依赖，支持 Gin、GF、Echo、Chi 等框架，基于标准库 `http.Server` 统一管理。

## GWF 特点
- 零第三方依赖，仅使用 Go 标准库
- 能够平滑地关闭 `http.Server`，超时后自动强制关闭
- 能够平滑地重启 `http.Server`（支持 Unix `syscall.Exec` 与 Windows）
- 适配任意基于 `http.Handler` 的 `Golang Web` 框架
- 支持自定义 `*slog.Logger`、优雅关闭超时时间、监听信号与 TLS
- 支持 `StartContext(ctx)`，方便集成到上层生命周期管理与单元测试
- 支持 `http` 关闭之后，通过 `closeFunc` 进行资源释放（如数据库连接等），且保证只执行一次

## 快速开始

> 可以查看 `cmd/` 目录下的完整示例

**基础用法**

```go
package main

import (
	"log/slog"
	"net/http"
	"os"

	"github.com/aveyuan/gwf"
	"github.com/gin-gonic/gin"
)

func main() {
	r := gin.Default()
	r.GET("/", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"message": "pong",
		})
	})

	server := gwf.NewHttpServer(&http.Server{
		Addr:    ":8081",
		Handler: r,
	})

	if err := server.Start(); err != nil {
		slog.Error("服务运行失败", "error", err)
		os.Exit(1)
	}
}
```

**进阶用法**

```go
package main

import (
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/aveyuan/gwf"
	"github.com/gin-gonic/gin"
)

func main() {
	// 自定义 slog.Logger
	logger := slog.Default()
	// 定义带缓冲的重启通道，避免并发请求阻塞平滑关闭
	restartChan := make(chan struct{}, 1)
	// 定义 http 停止后需要关闭的资源，例如 db 等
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
		// 非阻塞向重启通道发送信号，通知 gwf 进行重启
		select {
		case restartChan <- struct{}{}:
		default:
		}

		c.JSON(http.StatusOK, gin.H{
			"message": "restarting",
		})
	})

	server := gwf.NewHttpServer(
		&http.Server{
			Addr:    ":8081",
			Handler: r,
		},
		gwf.WithCloseFunc(closeFunc),
		gwf.WithLogger(logger),
		gwf.WithRestartChan(restartChan),
		gwf.WithShutdownTimeout(10*time.Second),
	)

	if err := server.Start(); err != nil {
		logger.Error("服务运行失败", "error", err)
		os.Exit(1)
	}
}
```

## 可用选项

| 选项 | 说明 |
| --- | --- |
| `WithLogger(*slog.Logger)` | 设置自定义 `slog.Logger`（传入 `nil` 时忽略） |
| `WithRestartChan(chan struct{})` | 设置触发重启的通道 |
| `WithCloseFunc(func())` | 设置 HTTP 服务停止后的资源清理回调 |
| `WithShutdownTimeout(time.Duration)` | 设置平滑关闭超时时间（默认 `5s`） |
| `WithSignals(...os.Signal)` | 设置监听的退出信号（默认 `SIGINT`, `SIGTERM`） |
| `WithTLS(certFile, keyFile string)` | 启用 HTTPS 服务 |

## 使用案例
微微CMS www.vvcms.cn
