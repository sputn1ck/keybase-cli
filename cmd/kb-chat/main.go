package main

import (
	"context"
	"encoding/json"
	"os"
	"os/signal"
	"syscall"

	"keybase-cli/internal/app"
	"keybase-cli/internal/keybase"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := app.Run(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil {
		_ = json.NewEncoder(os.Stderr).Encode(keybase.ErrorInfo(err))
		os.Exit(1)
	}
}
