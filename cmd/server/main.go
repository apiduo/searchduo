package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"search-aggregator/internal/config"
	"search-aggregator/internal/core"
	"search-aggregator/internal/gateway"
	"search-aggregator/internal/provider"
	_ "search-aggregator/internal/provider" // 触发各 adapter 的 init() 注册
)

// isLoopback 判断监听地址是否仅绑定回环（本地开发可免鉴权）。
func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return false // ":8080" 绑定所有网卡，非回环
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback() || host == "localhost"
}

func main() {
	cfgPath := flag.String("config", "config.json", "path to config.json")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	// H1/M8：启动前集中校验，拒绝占位凭据/非法策略/无可用 provider。
	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid config: %v", err)
	}
	// H1：非回环监听必须有有效密钥；示例/占位密钥一律拒绝，避免公开示例值被直接利用。
	auth := strings.TrimSpace(cfg.Server.AuthKey)
	if auth == "sk-search" || strings.HasPrefix(auth, "sk-change-me") {
		log.Fatalf("refusing to start with example/placeholder server.auth_key; set a real SEARCH_AUTH_KEY")
	}
	if auth == "" && !isLoopback(cfg.Server.Addr) {
		log.Fatalf("refusing to start on %s without server.auth_key (set SEARCH_AUTH_KEY)", cfg.Server.Addr)
	}

	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	entries, err := provider.Build(cfg.Providers, timeout)
	if err != nil {
		log.Fatalf("build providers: %v", err)
	}
	enabled := 0
	for _, e := range entries {
		if e.Enabled {
			enabled++
			log.Printf("provider registered: %s (%s) priority=%d", e.Provider.Name(), e.Type, e.Priority)
		}
	}

	engine := core.NewEngine(entries, cfg.Strategy)
	// 请求总预算 = 上游超时 + 余量（覆盖 fallback 切换与 all 聚合）。
	budget := timeout + 2*time.Second
	handler := gateway.NewHandler(engine, cfg.Server.AuthKey, budget)

	srv := &http.Server{
		Addr:              cfg.Server.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second, // M7：完整请求体读取超时
		// N4：写超时须覆盖「读请求体 + 检索预算 + 写响应」全过程，避免计费后连接被切断。
		WriteTimeout: 15*time.Second + budget + 5*time.Second,
		IdleTimeout:  60 * time.Second,
	}

	go func() {
		log.Printf("search-aggregator listening on %s (strategy=%s, providers=%d)", cfg.Server.Addr, cfg.Strategy, enabled)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("serve: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	log.Printf("server stopped")
}
