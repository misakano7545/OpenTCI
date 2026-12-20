package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/misakano7545/OpenTCI/internal/console"
)

func main() {
	cfg := console.DefaultConfig()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := console.Run(ctx, cfg); err != nil {
		log.Fatalf("console: %v", err)
	}
}
