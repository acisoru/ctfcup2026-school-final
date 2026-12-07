package main

import (
	"context"
	"io"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"aquaflux.ctfcup.kube/checkers/aquaflux/client"
	"aquaflux.ctfcup.kube/checkers/aquaflux/protocol"
)

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return protocol.RunWith(ctx, args, stdout, stderr, protocol.Actions{
		Check: func(ctx context.Context, host string) error {
			api, err := connect(host)
			if err != nil {
				return err
			}
			defer api.Close()
			return api.Check(ctx)
		},
		Put: func(ctx context.Context, host, _, flag string, _ int) (client.State, error) {
			api, err := connect(host)
			if err != nil {
				return client.State{}, err
			}
			defer api.Close()
			return api.Put(ctx, flag)
		},
		Get: func(ctx context.Context, host string, state client.State, flag string, _ int) error {
			api, err := connect(host)
			if err != nil {
				return err
			}
			defer api.Close()
			return api.Get(ctx, state, flag)
		},
	})
}

func connect(host string) (*client.Client, error) {
	return client.New(apiEndpoint(host), client.Config{InsecureSkipVerify: true})
}

func apiEndpoint(host string) string {
	if !strings.Contains(host, "://") {
		if net.ParseIP(host) != nil {
			host = net.JoinHostPort(host, "6443")
		}
		host = "https://" + host
	}
	u, err := url.Parse(host)
	if err == nil && u.Hostname() != "" && u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), "6443")
		host = u.String()
	}
	return host
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
