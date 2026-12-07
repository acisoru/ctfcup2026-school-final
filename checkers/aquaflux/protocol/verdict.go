package protocol

import (
	"context"
	"errors"
	"fmt"
	"io"

	"aquaflux.ctfcup.kube/checkers/aquaflux/client"
)

const (
	OK      = 101
	Corrupt = 102
	Mumble  = 103
	Down    = 104
	Error   = 110
)

func verdict(err error, stdout, stderr io.Writer) int {
	detail := client.Diagnostic(err)
	switch {
	case err == nil:
		return OK
	case errors.Is(err, client.ErrCorrupt):
		return finish(Corrupt, "Stored flag unavailable or incorrect", detail, stdout, stderr)
	case errors.Is(err, client.ErrMumble):
		return finish(Mumble, "Invalid service response", detail, stdout, stderr)
	case errors.Is(err, client.ErrDown), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return finish(Down, "Service unavailable", detail, stdout, stderr)
	default:
		return finish(Error, "Checker error", detail, stdout, stderr)
	}
}

func finish(code int, public, private string, stdout, stderr io.Writer) int {
	if _, err := fmt.Fprintln(stdout, public); err != nil {
		code = Error
	}
	if private != "" {
		if _, err := fmt.Fprintln(stderr, private); err != nil {
			code = Error
		}
	}
	return code
}
