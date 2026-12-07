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

	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/lab"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/policy"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/reconcile"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/tenants"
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
	token := flag.String(
		"token-file",
		"",
		"controller discovery token, or tenant token with --namespace",
	)
	namespace := flag.String("namespace", "", "optional single enrolled tenant namespace")
	poll := flag.Duration("poll", 250*time.Millisecond, "interval between report scans")

	flag.Parse()

	if flag.NArg() != 0 || (*namespace != "" && !policy.TenantNamespace(*namespace)) ||
		*poll < 50*time.Millisecond ||
		*poll > 5*time.Second {
		return errors.New(
			"expected an optional tenant namespace, a 50ms–5s poll interval and no positional arguments",
		)
	}

	api, err := lab.NewClient(*origin, *ca, *token)
	if err != nil {
		return err
	}

	if *namespace != "" {
		controller := reconcile.Controller{API: api, Namespace: *namespace, PollInterval: *poll}
		controller.Run(ctx)
		return nil
	}

	controller := tenants.Controller{
		API: api, Account: identity.LabAccount,
		NewReconciler: func(namespace, token string) (func(context.Context), error) {
			tenantAPI, err := lab.NewTokenClient(*origin, *ca, token)
			if err != nil {
				return nil, err
			}

			worker := &reconcile.Controller{API: tenantAPI, Namespace: namespace, PollInterval: *poll}
			return worker.Run, nil
		},
	}
	return controller.Run(ctx)
}
