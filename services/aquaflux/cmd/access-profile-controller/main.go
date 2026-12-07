package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/lab"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/policy"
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
		"controller, tenant policy, or cleanup service account token",
	)
	namespace := flag.String("namespace", "", "optional single enrolled tenant namespace")
	sweep := flag.Bool(
		"sweep",
		false,
		"run only the system cleanup; shared mode includes cleanup by default",
	)
	poll := flag.Duration("poll", 250*time.Millisecond, "interval between policy scans")

	flag.Parse()

	if flag.NArg() != 0 || (*sweep && *namespace != "") ||
		(*namespace != "" && !policy.TenantNamespace(*namespace)) ||
		*poll < 50*time.Millisecond ||
		*poll > 5*time.Second {
		return errors.New(
			"expected an optional tenant namespace or --sweep, a 50ms–5s poll interval and no positional arguments",
		)
	}

	api, err := lab.NewClient(*origin, *ca, *token)
	if err != nil {
		return err
	}

	if *sweep {
		cleanup := policy.Cleanup{API: api, PollInterval: *poll}
		cleanup.Run(ctx)
		return nil
	}

	if *namespace != "" {
		controller := policy.Controller{API: api, Namespace: *namespace, PollInterval: *poll}
		controller.Run(ctx)
		return nil
	}

	// The shared controller reconciles every tenant's AccessProfiles and also
	// owns the system cleanup pass; no separate cleanup process is needed.
	var running sync.WaitGroup

	running.Add(1)
	go func() {
		defer running.Done()

		cleanup := policy.Cleanup{API: api, PollInterval: *poll}
		cleanup.Run(ctx)
	}()

	running.Add(1)
	go func() {
		defer running.Done()

		controller := tenants.Controller{
			API: api, Account: identity.PolicyAccount,
			NewReconciler: func(namespace, token string) (func(context.Context), error) {
				tenantAPI, err := lab.NewTokenClient(*origin, *ca, token)
				if err != nil {
					return nil, err
				}

				worker := &policy.Controller{API: tenantAPI, Namespace: namespace, PollInterval: *poll}
				return worker.Run, nil
			},
		}
		if err := controller.Run(ctx); err != nil {
			log.Print(err)
		}
	}()

	running.Wait()
	return nil
}
