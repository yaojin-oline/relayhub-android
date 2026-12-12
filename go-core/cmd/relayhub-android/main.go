package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"relayhub/internal/adapters"
	"relayhub/internal/api"
	"relayhub/internal/secure"
	"relayhub/internal/service"
	"relayhub/internal/store"
	_ "relayhub/internal/store/sqlite"
)

func main() {
	var (
		addr     = flag.String("addr", "127.0.0.1:8787", "本地监听地址")
		dataDir  = flag.String("data-dir", "data", "数据目录")
		portFile = flag.String("port-file", "", "写入实际监听地址的文件路径（供 Android 原生客户端读取）")
	)
	flag.Parse()

	absData, err := filepath.Abs(*dataDir)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(absData, 0o755); err != nil {
		log.Fatal(err)
	}
	logPath := filepath.Join(absData, "relayhub.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		log.SetOutput(io.MultiWriter(logFile, os.Stdout))
		defer logFile.Close()
	}

	st, err := store.Open(context.Background(), store.Options{Path: filepath.Join(absData, "relayhub.db")})
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	keyring, err := secure.LoadKeyring(filepath.Join(absData, "secret.key"))
	if err != nil {
		log.Fatalf("加载密钥失败: %v", err)
	}
	rulesPath := filepath.Join(absData, "domain_rules.json")
	if _, err := os.Stat(rulesPath); os.IsNotExist(err) {
		_ = os.WriteFile(rulesPath, []byte(adapters.DefaultRulesJSON()), 0o644)
	}

	mgr, err := service.NewManager(context.Background(), st, keyring, absData)
	if err != nil {
		log.Fatalf("初始化服务失败: %v", err)
	}
	defer mgr.Close()
	mgr.MigratePlaintextTokens(context.Background())

	listener, actualAddr, err := listenWithFallback(*addr)
	if err != nil {
		log.Fatalf("监听 %s 失败: %v", *addr, err)
	}

	if *portFile != "" {
		_ = os.WriteFile(*portFile, []byte("http://"+actualAddr), 0o600)
	}

	server := &http.Server{
		Handler:           api.New(mgr, absData).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("HTTP 服务退出: %v", err)
		}
	}()
	mgr.StartScheduler(ctx)

	log.Printf("RelayHub Android Core 已启动: http://%s (数据目录: %s)", actualAddr, absData)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	_ = server.Shutdown(shutdownCtx)
}

func listenWithFallback(addr string) (net.Listener, string, error) {
	ln, err := net.Listen("tcp", addr)
	if err == nil {
		return ln, ln.Addr().String(), nil
	}
	host, port, splitErr := net.SplitHostPort(addr)
	if splitErr != nil || host != "127.0.0.1" {
		return nil, "", err
	}
	var p int
	fmt.Sscanf(port, "%d", &p)
	for i := 1; i <= 20; i++ {
		candidate := fmt.Sprintf("%s:%d", host, p+i)
		ln, e := net.Listen("tcp", candidate)
		if e == nil {
			return ln, ln.Addr().String(), nil
		}
	}
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return nil, "", err
	}
	return ln, ln.Addr().String(), nil
}
