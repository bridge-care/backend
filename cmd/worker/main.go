package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/bridge-care/backend/internal/platform/logger"
)

func main() {
	logger.Setup(os.Getenv("APP_ENV"))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger.Info("bridge care compatibility worker idle")
	<-ctx.Done()
}
