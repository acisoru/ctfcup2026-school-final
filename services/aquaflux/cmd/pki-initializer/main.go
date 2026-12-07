package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/user"
	"strconv"

	"aquaflux.ctfcup.kube/services/aquaflux/internal/pki"
)

func environment(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}

	return fallback
}

func owner(name string) (pki.Owner, error) {
	account, err := user.Lookup(name)
	if err != nil {
		return pki.Owner{}, err
	}

	uid, err := strconv.Atoi(account.Uid)
	if err != nil {
		return pki.Owner{}, err
	}

	gid, err := strconv.Atoi(account.Gid)
	return pki.Owner{UID: uid, GID: gid}, err
}

func run() error {
	var config pki.Config
	flag.StringVar(
		&config.Dir,
		"pki-dir",
		environment("AQUAFLUX_PKI_DIR", "/etc/aquaflux/pki"),
		"directory for service credentials",
	)
	flag.StringVar(
		&config.StateDir,
		"state-dir",
		environment("AQUAFLUX_STATE_DIR", "/var/lib/aquaflux"),
		"persistent state directory",
	)
	flag.StringVar(
		&config.Endpoint,
		"endpoint",
		environment("AQUAFLUX_API_ENDPOINT", "https://127.0.0.1:6443"),
		"public HTTPS API origin",
	)

	layout := flag.String("layout", "native", "native or container credential layout")

	flag.Parse()

	if flag.NArg() != 0 || (*layout != "native" && *layout != "container") {
		return errors.New("expected native or container layout and no positional arguments")
	}

	if os.Geteuid() != 0 {
		return errors.New("PKI initialization requires root to set credential ownership")
	}

	config.Container = *layout == "container"
	config.Root = pki.Owner{UID: 0, GID: 0}

	var err error

	config.Service, err = owner("aquaflux")
	if err != nil {
		return fmt.Errorf("service account: %w", err)
	}

	if !config.Container {
		config.Issuer, err = owner("aquaflux-issuer")
		if err != nil {
			return fmt.Errorf("issuer account: %w", err)
		}
	}

	return pki.Initialize(config)
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
