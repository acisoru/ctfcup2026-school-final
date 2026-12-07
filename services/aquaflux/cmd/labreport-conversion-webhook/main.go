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

	"aquaflux.ctfcup.kube/services/aquaflux/internal/conversion"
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
	listen := flag.String("listen", "127.0.0.1:9446", "loopback conversion webhook listen address")
	cert := flag.String("tls-cert", "", "conversion serving certificate")
	key := flag.String("tls-key", "", "conversion serving private key")

	flag.Parse()

	if flag.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}

	mux := http.NewServeMux()
	mux.Handle(conversion.Path, conversion.Handler())
	mux.HandleFunc(
		"GET /readyz",
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) },
	)
	return webhook.Serve(ctx, *listen, *cert, *key, mux)
}
