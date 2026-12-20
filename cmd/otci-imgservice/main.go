package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/misakano7545/OpenTCI/internal/imgservice"
)

func main() {
	cfg := imgservice.DefaultConfig()
	if len(os.Args) > 1 && os.Args[1] == "version" {
		log.Println(imgserviceVersion())
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := imgservice.Run(ctx, cfg); err != nil {
		log.Fatalf("imgservice: %v", err)
	}
}

func imgserviceVersion() string { return "OpenTCI imgservice 2.6.1" }
