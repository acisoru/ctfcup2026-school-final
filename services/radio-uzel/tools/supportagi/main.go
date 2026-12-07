package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const defaultSpoolRoot = "/var/spool/radio/support"

var inboxDir = defaultSpoolRoot + "/incoming"

type sourceMeta struct {
	System    string `json:"system"`
	Channel   string `json:"channel"`
	Extension string `json:"extension"`
	CallID    string `json:"call_id,omitempty"`
}

type callerMeta struct {
	Phone     string `json:"phone,omitempty"`
	Validated bool   `json:"validated"`
}

type requestMeta struct {
	Kind string `json:"kind"`
	Code string `json:"code"`
}

type ticketMeta struct {
	Schema    string      `json:"schema"`
	ID        string      `json:"id"`
	CreatedAt string      `json:"created_at"`
	Source    sourceMeta  `json:"source"`
	Caller    callerMeta  `json:"caller"`
	Request   requestMeta `json:"request"`
	Priority  string      `json:"priority"`
	Tags      []string    `json:"tags"`
}

type agiSession struct {
	in  *bufio.Reader
	out *bufio.Writer
}

func main() {
	if v := os.Getenv("RADIO_SUPPORT_SPOOL"); v != "" {
		inboxDir = v + "/incoming"
	}
	if len(os.Args) != 3 {
		fatal("usage: supportagi phone callid")
	}

	session := &agiSession{
		in:  bufio.NewReader(os.Stdin),
		out: bufio.NewWriter(os.Stdout),
	}
	session.readEnvironment()

	phone := sanitizeDigits(os.Args[1], 32)
	callID := sanitizeASCII(os.Args[2], 64)
	code := session.readDTMF(64, 10000)

	id, err := newUUID()
	if err != nil {
		fatal(err)
	}
	if err := os.MkdirAll(inboxDir, 0770); err != nil {
		fatal(err)
	}

	meta := ticketMeta{
		Schema:    "radiouzel.city-support.v1",
		ID:        id,
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		Source: sourceMeta{
			System:    "radiouzel",
			Channel:   "asterisk",
			Extension: "8",
			CallID:    callID,
		},
		Caller: callerMeta{
			Phone:     phone,
			Validated: false,
		},
		Request: requestMeta{
			Kind: "dtmf",
			Code: code,
		},
		Priority: "normal",
		Tags:     []string{"city-support"},
	}

	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		fatal(err)
	}
	data = append(data, '\n')

	stamp := time.Now().UTC().Format("20060102T150405Z")
	base := stamp + "-" + id
	tmpMeta := filepath.Join(inboxDir, base+".meta.json.tmp")
	finalMeta := filepath.Join(inboxDir, base+".meta.json")
	if err := os.WriteFile(tmpMeta, data, 0640); err != nil {
		fatal(err)
	}
	if err := os.Rename(tmpMeta, finalMeta); err != nil {
		fatal(err)
	}
}

func (s *agiSession) readEnvironment() {
	for {
		line, err := s.in.ReadString('\n')
		if err != nil {
			fatal(err)
		}
		if strings.TrimSpace(line) == "" {
			return
		}
	}
}

func (s *agiSession) readDTMF(maxDigits, timeoutMS int) string {
	var code strings.Builder
	for code.Len() < maxDigits {
		result, ok := s.waitForDigit(timeoutMS)
		if !ok || result == 48 {
			break
		}
		if result < 48 || result > 57 {
			continue
		}
		code.WriteByte(byte(result))
	}
	return code.String()
}

func (s *agiSession) waitForDigit(timeoutMS int) (int, bool) {
	command := "WAIT FOR DIGIT " + strconv.Itoa(timeoutMS)
	if _, err := s.out.WriteString(command + "\n"); err != nil {
		return 0, false
	}
	if err := s.out.Flush(); err != nil {
		return 0, false
	}
	response, err := s.in.ReadString('\n')
	if err != nil {
		return 0, false
	}
	fields := strings.Fields(strings.TrimSpace(response))
	if len(fields) < 2 {
		return 0, false
	}
	resultIndex := strings.Index(fields[1], "result=")
	if resultIndex < 0 {
		return 0, false
	}
	value, err := strconv.Atoi(fields[1][resultIndex+len("result="):])
	if err != nil {
		return 0, false
	}
	return value, true
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return strings.Join([]string{
		hex.EncodeToString(b[0:4]),
		hex.EncodeToString(b[4:6]),
		hex.EncodeToString(b[6:8]),
		hex.EncodeToString(b[8:10]),
		hex.EncodeToString(b[10:16]),
	}, "-"), nil
}

func sanitizeDigits(s string, max int) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > max {
		return ""
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return s
}

func sanitizeASCII(s string, max int) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > max {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return ""
		}
	}
	return s
}

func fatal(v any) {
	fmt.Fprintln(os.Stderr, v)
	os.Exit(1)
}
