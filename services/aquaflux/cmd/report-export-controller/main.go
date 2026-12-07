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

	"aquaflux.ctfcup.kube/services/aquaflux/internal/export"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/lab"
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
	token := flag.String("token-file", "", "aquaflux-system/aquaflux-export service account token")
	poll := flag.Duration("poll", 250*time.Millisecond, "interval between export scans")
	ttl := flag.Duration(
		"permit-ttl",
		export.DefaultPermitTTL,
		"period in which a snapshot approval may be used",
	)
	recovery := flag.Duration(
		"recovery",
		export.DefaultRecovery,
		"period to retain expired permits for recovery",
	)

	flag.Parse()

	if flag.NArg() != 0 || *poll < 50*time.Millisecond || *poll > 5*time.Second {
		return errors.New("expected a poll interval of 50ms–5s and no positional arguments")
	}

	if *ttl < time.Second || *ttl > 24*time.Hour || *recovery < time.Second ||
		*recovery > 7*24*time.Hour {
		return errors.New("expected permit TTL of 1s–24h and recovery interval of 1s–7d")
	}

	api, err := lab.NewClient(*origin, *ca, *token)
	if err != nil {
		return err
	}

	export.Run(
		ctx,
		api,
		export.ControllerSet{
			Permit: &export.PermitController{API: api, PermitTTL: *ttl, Recovery: *recovery},
			Export: &export.ExportController{API: api},
		},
		*poll,
	)
	return nil
}
