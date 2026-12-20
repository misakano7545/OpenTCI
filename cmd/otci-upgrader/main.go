package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/misakano7545/OpenTCI/internal/upgrader"
)

func main() {
	showVersion := flag.Bool("version", false, "print version")
	flag.Parse()
	if *showVersion {
		fmt.Printf("OpenTCI upgrader %s\n", upgrader.DefaultConfig().Version)
		return
	}
	cfg := upgrader.DefaultConfig()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := upgrader.Run(ctx, cfg); err != nil {
		log.Fatalf("upgrader: %v", err)
	}
}
