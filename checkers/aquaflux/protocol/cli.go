package protocol

import (
	"context"
	"encoding/json"
	"io"
	"strconv"
	"time"

	"aquaflux.ctfcup.kube/checkers/aquaflux/client"
)

const timeout = 60 * time.Second
const vulns = 5

type Actions struct {
	Check func(ctx context.Context, host string) error
	Put   func(ctx context.Context, host, id, flag string, vuln int) (client.State, error)
	Get   func(ctx context.Context, host string, state client.State, flag string, vuln int) error
}

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return RunWith(ctx, args, stdout, stderr, Actions{})
}

func RunWith(ctx context.Context, args []string, stdout, stderr io.Writer, actions Actions) int {
	usage := func() int {
		return finish(Error, "Invalid checker arguments", "usage: check HOST | put HOST FLAG_ID FLAG VULN | get HOST PRIVATE_FLAG_ID FLAG VULN", stdout, stderr)
	}
	unwired := func() int {
		return finish(Down, "Service unavailable", "Live Aquaflux workflow was not configured", stdout, stderr)
	}

	if len(args) == 0 {
		return usage()
	}

	if len(args) < 2 || !validArgument(args[1], 1024) {
		return usage()
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	switch args[0] {
	case "check":
		if len(args) != 2 {
			return usage()
		}
		if actions.Check == nil {
			return unwired()
		}
		return verdict(actionResult(ctx, actions.Check(ctx, args[1])), stdout, stderr)

	case "put", "get":
		if len(args) != 5 || args[3] == "" || !validArgument(args[4], 10) {
			return usage()
		}
		vuln, err := strconv.Atoi(args[4])
		if err != nil || vuln < 1 || vuln > vulns {
			return usage()
		}
		if args[0] == "get" {
			state, ok := parseState(args[2])
			if !ok {
				return finish(Corrupt, "Invalid private flag ID", "", stdout, stderr)
			}
			if actions.Get == nil {
				return unwired()
			}
			return verdict(actionResult(ctx, actions.Get(ctx, args[1], state, args[3], vuln)), stdout, stderr)
		}
		if !validArgument(args[2], 1024) {
			return usage()
		}
		if actions.Put == nil {
			return unwired()
		}
		state, err := actions.Put(ctx, args[1], args[2], args[3], vuln)
		if err := actionResult(ctx, err); err != nil {
			return verdict(err, stdout, stderr)
		}
		if !state.Valid() {
			return finish(Error, "Checker error", "Workflow returned invalid private state", stdout, stderr)
		}
		privateID, err := json.Marshal(state)
		if err != nil || len(privateID) > maxPrivateIDBytes {
			return finish(Error, "Checker error", "Workflow returned unencodable or oversized private state", stdout, stderr)
		}
		if _, err := stderr.Write(append(privateID, '\n')); err != nil {
			return Error
		}
		if err := json.NewEncoder(stdout).Encode(state.Report); err != nil {
			return Error
		}
		return OK
	default:
		return usage()
	}
}

func actionResult(ctx context.Context, err error) error {
	if err != nil {
		return err
	}
	return ctx.Err()
}
