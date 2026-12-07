package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"aquaflux.ctfcup.kube/services/aquaflux/internal/lab"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/webhook"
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
	token := flag.String("token-file", "", "admission service account token")
	listen := flag.String("listen", "127.0.0.1:9445", "loopback webhook listen address")
	cert := flag.String("tls-cert", "", "webhook serving certificate")
	key := flag.String("tls-key", "", "webhook serving private key")

	flag.Parse()

	if flag.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}

	api, err := lab.NewClient(*origin, *ca, *token)
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.Handle(lab.ValidatePath, lab.Admission(api, false))
	mux.Handle(lab.MutatePath, lab.Admission(api, true))
	mux.HandleFunc(
		"GET /readyz",
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) },
	)
	return webhook.Serve(ctx, *listen, *cert, *key, mux)
}
