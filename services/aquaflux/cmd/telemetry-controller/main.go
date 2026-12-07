package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"aquaflux.ctfcup.kube/services/aquaflux/internal/lab"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/telemetry"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	origin := flag.String("api", "", "HTTPS Kubernetes API origin")
	ca := flag.String("api-ca", "", "Kubernetes serving CA bundle")
	token := flag.String("token-file", "", "telemetry service account token")
	interval := flag.Duration("poll", 5*time.Second, "telemetry polling interval")

	flag.Parse()

	if flag.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}

	api, err := lab.NewClient(*origin, *ca, *token)
	if err != nil {
		return err
	}

	return (&telemetry.Controller{API: api, PollInterval: *interval}).Run(ctx)
}
