package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"agy-computer-use/internal/mcp"
	"agy-computer-use/internal/native"
	"agy-computer-use/internal/policy"
	"agy-computer-use/internal/session"
	"agy-computer-use/internal/tools"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	binPath, err := native.ResolveBinary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agy-cu-server] %v\n", err)
		os.Exit(1)
	}

	client, err := native.Spawn(binPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[agy-cu-server] spawn native daemon: %v\n", err)
		os.Exit(1)
	}
	defer func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = client.StopCapture(cleanCtx)
		_ = client.Close()
	}()

	guard := policy.NewGuard()
	mgr := session.NewManager(client, guard)
	defer func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = mgr.End(cleanCtx)
	}()

	srv := mcp.NewServer("agy-computer-use", "0.0.1")
	tools.RegisterAll(srv, mgr)

	if err := srv.ServeStdio(ctx, os.Stdin, os.Stdout); err != nil && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "[agy-cu-server] serve error: %v\n", err)
		os.Exit(1)
	}
}
