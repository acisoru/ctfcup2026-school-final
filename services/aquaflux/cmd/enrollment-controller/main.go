package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"aquaflux.ctfcup.kube/services/aquaflux/internal/enrollment"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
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
	apiCA := flag.String("api-ca", "", "Kubernetes serving CA bundle")
	clientCert := flag.String("client-cert", "", "enrollment component client certificate")
	clientKey := flag.String("client-key", "", "enrollment component client key")
	endpoint := flag.String(
		"endpoint",
		"",
		"informational public HTTPS API origin (default: --api)",
	)
	dir := flag.String("signer-dir", "", "dedicated persistent player signer directory")
	initialize := flag.Bool(
		"init-pki",
		false,
		"initialize offline if absent and print the public player CA",
	)
	listen := flag.String("listen", "127.0.0.1:9444", "loopback webhook listen address")
	servingCert := flag.String("tls-cert", "", "webhook serving certificate")
	servingKey := flag.String("tls-key", "", "webhook serving key")
	poll := flag.Duration("poll", 250*time.Millisecond, "interval between registration scans")
	issue := flag.Duration(
		"issue-interval",
		100*time.Millisecond,
		"minimum interval between certificate signatures",
	)

	flag.Parse()

	if flag.NArg() != 0 || *dir == "" {
		return errors.New("expected --signer-dir and no positional arguments")
	}

	if *initialize {
		signer, err := identity.Initialize(*dir)
		if err != nil {
			return err
		}

		_, err = os.Stdout.Write(signer.CertificatePEM())
		return err
	}

	if *poll < 50*time.Millisecond || *poll > 5*time.Second || *issue < 10*time.Millisecond ||
		*issue > time.Minute {
		return errors.New("poll must be 50ms–5s and issue-interval 10ms–1m")
	}

	host, port, err := net.SplitHostPort(*listen)

	n, numberErr := strconv.ParseUint(port, 10, 16)
	if err != nil || numberErr != nil || n == 0 || host != "127.0.0.1" {
		return errors.New("webhook requires a loopback IPv4 address and fixed port")
	}

	signer, err := identity.Load(*dir)
	if err != nil {
		return err
	}

	api, err := kube.NewFromFiles(*server, *apiCA, *clientCert, *clientKey)
	if err != nil {
		return err
	}
	defer api.Close()

	if *endpoint == "" {
		*endpoint = api.Endpoint()
	}

	u, err := url.Parse(*endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" ||
		u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") ||
		u.RawPath != "" ||
		u.ForceQuery {
		return errors.New("endpoint must be an HTTPS origin")
	}

	cert, err := tls.LoadX509KeyPair(*servingCert, *servingKey)
	if err != nil {
		return fmt.Errorf("load webhook serving key pair: %w", err)
	}

	controller := &enrollment.Controller{
		API:           api,
		Signer:        signer,
		Endpoint:      "https://" + u.Host,
		PollInterval:  *poll,
		IssueInterval: *issue,
	}
	if err := controller.Check(ctx); err != nil {
		return fmt.Errorf("check enrollment API: %w", err)
	}

	mux := http.NewServeMux()
	mux.Handle(enrollment.AdmissionPath, enrollment.Admission())
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		check, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()

		if err := controller.Check(check); err != nil {
			http.Error(w, "enrollment API unavailable", http.StatusServiceUnavailable)
			return
		}

		w.WriteHeader(http.StatusOK)
	})

	const readTimeout = 3 * time.Second

	svc := &http.Server{
		Addr:    *listen,
		Handler: mux,
		TLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{cert},
		},
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       readTimeout,
		// Leave time to flush a TLS rejection after a stalled request times out.
		WriteTimeout:   readTimeout + time.Second,
		IdleTimeout:    15 * time.Second,
		MaxHeaderBytes: 16 << 10,
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	workDone := make(chan struct{})

	go func() {
		defer close(workDone)

		controller.Run(ctx)
	}()

	served := make(chan error, 1)
	go func() { served <- svc.ListenAndServeTLS("", "") }()

	select {
	case <-ctx.Done():
		shutdown, stop := context.WithTimeout(context.Background(), 4*time.Second)
		defer stop()

		err := svc.Shutdown(shutdown)
		if err != nil {
			_ = svc.Close()
		}

		<-workDone
		return err
	case err := <-served:
		cancel()
		<-workDone
		return err
	}
}
