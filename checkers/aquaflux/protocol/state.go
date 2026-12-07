package protocol

import (
	"encoding/json"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"aquaflux.ctfcup.kube/checkers/aquaflux/client"
)

const maxPrivateIDBytes = 64 << 10

func validArgument(arg string, max int) bool {
	return arg != "" &&
		len(arg) <= max &&
		utf8.ValidString(arg) &&
		strings.IndexFunc(arg, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		}) < 0
}

func parseState(arg string) (client.State, bool) {
	var state client.State
	if len(arg) > maxPrivateIDBytes {
		return state, false
	}
	decoder := json.NewDecoder(strings.NewReader(arg))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&state) != nil || !state.Valid() {
		return client.State{}, false
	}
	var trailing json.RawMessage
	if decoder.Decode(&trailing) != io.EOF {
		return client.State{}, false
	}
	return state, true
}
