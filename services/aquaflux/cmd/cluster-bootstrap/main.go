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

	"aquaflux.ctfcup.kube/services/aquaflux/internal/bootstrap"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/kube"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	server := flag.String("api", "", "HTTPS Kubernetes API origin")
	ca := flag.String("api-ca", "", "Kubernetes serving CA bundle")
	cert := flag.String("client-cert", "", "local bootstrap provisioning certificate")
	key := flag.String("client-key", "", "local bootstrap provisioning key")
	phase := flag.String("phase", "", "prepare, activate-admission or activate-enrollment")
	crdDir := flag.String("crds", "config/crd/bases", "directory of checked-in CRD definitions")
	rbacDir := flag.String("rbac", "config/rbac", "directory of static RBAC manifests")
	cap := flag.Int("registration-limit", 4096, "cap on retained and pending Registration objects")
	webhookURL := flag.String("enrollment-webhook", "", "loopback HTTPS enrollment webhook URL")
	webhookCA := flag.String("enrollment-webhook-ca", "", "enrollment webhook serving CA bundle")
	admissionURL := flag.String("admission-url", "", "loopback HTTPS resource webhook origin")
	admissionCA := flag.String("admission-ca", "", "resource webhook serving CA bundle")
	conversionURL := flag.String("conversion-url", "", "loopback HTTPS report conversion origin")
	conversionCA := flag.String("conversion-ca", "", "report conversion serving CA bundle")
	timeout := flag.Duration("timeout", 90*time.Second, "bootstrap deadline")

	flag.Parse()

	if flag.NArg() != 0 ||
		(*phase != "prepare" && *phase != "activate-admission" && *phase != "activate-enrollment") ||
		*timeout <= 0 {
		return errors.New(
			"expected --phase=prepare, activate-admission or activate-enrollment and positive --timeout",
		)
	}

	api, err := kube.NewFromFiles(*server, *ca, *cert, *key)
	if err != nil {
		return err
	}
	defer api.Close()

	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	if *phase == "prepare" {
		if *conversionCA == "" || *conversionURL == "" {
			return errors.New("prepare requires --conversion-url and --conversion-ca")
		}

		bundle, err := os.ReadFile(*conversionCA)
		if err != nil {
			return err
		}

		return bootstrap.Prepare(ctx, api, *crdDir, *rbacDir, *cap, *conversionURL, bundle)
	}

	if *phase == "activate-admission" {
		bundle, err := os.ReadFile(*admissionCA)
		if err != nil {
			return err
		}

		conversionBundle, err := os.ReadFile(*conversionCA)
		if err != nil {
			return err
		}

		return bootstrap.ActivateAdmission(
			ctx,
			api,
			*admissionURL,
			bundle,
			*conversionURL,
			conversionBundle,
		)
	}

	bundle, err := os.ReadFile(*webhookCA)
	if err != nil {
		return err
	}

	return bootstrap.ActivateEnrollment(ctx, api, *webhookURL, bundle)
}
