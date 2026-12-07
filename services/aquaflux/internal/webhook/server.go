package webhook

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"time"

	kjson "sigs.k8s.io/json"
)

const maxReviewBytes = 8 << 20

func JSON[Q, A any](review func(context.Context, *Q) (*A, bool)) http.Handler {
	slots := make(chan struct{}, 8)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "expected POST", http.StatusMethodNotAllowed)
			return
		}

		if media, _, _ := mime.ParseMediaType(
			r.Header.Get("Content-Type"),
		); media != "application/json" {
			http.Error(w, "expected JSON", http.StatusUnsupportedMediaType)
			return
		}

		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "webhook busy", http.StatusServiceUnavailable)
			return
		}

		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxReviewBytes))
		if err != nil {
			if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
				http.Error(w, "review too large", http.StatusRequestEntityTooLarge)
			} else {
				http.Error(w, "invalid review body", http.StatusBadRequest)
			}

			return
		}

		var request Q
		if strict, err := kjson.UnmarshalStrict(raw, &request); err != nil || len(strict) != 0 {
			http.Error(w, "invalid review JSON", http.StatusBadRequest)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		response, ok := review(ctx, &request)
		if !ok {
			http.Error(w, "invalid review envelope", http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	})
}

func Serve(ctx context.Context, listen, certFile, keyFile string, handler http.Handler) error {
	host, port, err := net.SplitHostPort(listen)

	n, numberErr := strconv.ParseUint(port, 10, 16)
	if err != nil || numberErr != nil || n == 0 || host != "127.0.0.1" {
		return errors.New("webhook requires a loopback IPv4 address and fixed port")
	}

	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return errors.New("invalid webhook serving key pair")
	}

	server := &http.Server{
		Addr:    listen,
		Handler: handler,
		TLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{cert},
		},
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       3 * time.Second,
		WriteTimeout:      6 * time.Second,
		IdleTimeout:       15 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	done := make(chan error, 1)
	go func() { done <- server.ListenAndServeTLS("", "") }()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()

		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return err
		}

		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			return err
		}

		return nil
	}
}
