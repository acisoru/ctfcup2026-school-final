package main

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	junge "github.com/skipper-ad/junge-checkers"
)

type Client struct {
	c     *junge.C
	base  string
	http  *http.Client
	login string
	pin   string
	phone string
	ua    string
}

const playerOrigin = "https://radiouzel.cup:8443"

var userAgents = []string{
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36",
	"Mozilla/5.0 (X11; Linux x86_64; rv:126.0) Gecko/20100101 Firefox/126.0",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Safari/605.1.15",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36 Edg/125.0.0.0",
}

func (a *Client) SIPProbe(phone string) {
	host := a.base
	host = strings.TrimPrefix(host, "https://")
	host = strings.Split(host, ":")[0]
	conn, err := net.ListenPacket("udp", "0.0.0.0:0")
	if err != nil {
		a.c.Downf("Service is down", "sip listen: %v", err)
	}
	defer conn.Close()
	localPort := conn.LocalAddr().(*net.UDPAddr).Port
	localIP := ""
	probe, err := net.Dial("udp", fmt.Sprintf("%s:5060", host))
	if err == nil {
		if addr, ok := probe.LocalAddr().(*net.UDPAddr); ok {
			localIP = addr.IP.String()
		}
		probe.Close()
	}
	callID := fmt.Sprintf("%x", randomInt(0xffffffff))
	tag := fmt.Sprintf("%08x", randomInt(0xffffffff))
	sdp := fmt.Sprintf(
		"v=0\r\no=c %d %d IN IP4 %s\r\ns=c\r\nc=IN IP4 %s\r\nt=0 0\r\nm=audio %d RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n",
		randomInt(0xffffffff), randomInt(0xffffffff), localIP, localIP, localPort,
	)
	invite := fmt.Sprintf(
		"INVITE sip:5@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s:%d;branch=z9hG4bK%08x\r\nFrom: <sip:%s@%s>;tag=%s\r\nTo: <sip:5@%s>\r\nContact: <sip:radio@%s:%d>\r\nCall-ID: %s@%s\r\nCSeq: 1 INVITE\r\nMax-Forwards: 70\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s",
		host, localIP, localPort, randomInt(0xffffffff), phone, host, tag, host, localIP, localPort, callID, localIP, len(sdp), sdp,
	)
	if _, err := conn.WriteTo([]byte(invite), &net.UDPAddr{IP: net.ParseIP(host), Port: 5060}); err != nil {
		a.c.Downf("Service is down", "sip invite: %v", err)
	}
	buf := make([]byte, 4096)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	toTag := ""
	attempts := 0
	for {
		n, _, err := conn.ReadFrom(buf)
		if err != nil {
			attempts++
			if attempts < 5 {
				_, _ = conn.WriteTo([]byte(invite), &net.UDPAddr{IP: net.ParseIP(host), Port: 5060})
				_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
				continue
			}
			a.c.Mumble("SIP broken", "no answer from IVR")
		}
		line := string(buf[:n])
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if strings.Contains(line, "200 OK") {
			if toIdx := strings.Index(line, "To:"); toIdx >= 0 {
				if idx := strings.Index(line[toIdx:], "tag="); idx >= 0 {
					rest := line[toIdx+idx+4:]
					if end := strings.IndexAny(rest, ";\r\n>"); end >= 0 {
						toTag = rest[:end]
					} else {
						toTag = rest
					}
				}
			}
			ack := fmt.Sprintf(
				"ACK sip:5@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s:%d;branch=z9hG4bK%08x\r\nFrom: <sip:radio@%s>;tag=%s\r\nTo: <sip:5@%s>;tag=%s\r\nContact: <sip:radio@%s:%d>\r\nCall-ID: %s@%s\r\nCSeq: 1 ACK\r\nMax-Forwards: 70\r\nContent-Length: 0\r\n\r\n",
				host, localIP, localPort, randomInt(0xffffffff), host, tag, host, toTag, localIP, localPort, callID, localIP,
			)
			_, _ = conn.WriteTo([]byte(ack), &net.UDPAddr{IP: net.ParseIP(host), Port: 5060})
			continue
		}
		if strings.HasPrefix(line, "MESSAGE ") {
			bye := fmt.Sprintf(
				"BYE sip:5@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s:%d;branch=z9hG4bK%08x\r\nFrom: <sip:radio@%s>;tag=%s\r\nTo: <sip:5@%s>;tag=%s\r\nContact: <sip:radio@%s:%d>\r\nCall-ID: %s@%s\r\nCSeq: 3 BYE\r\nMax-Forwards: 70\r\nContent-Length: 0\r\n\r\n",
				host, localIP, localPort, randomInt(0xffffffff), host, tag, host, toTag, localIP, localPort, callID, localIP,
			)
			_, _ = conn.WriteTo([]byte(bye), &net.UDPAddr{IP: net.ParseIP(host), Port: 5060})
			return
		}
	}
}

func NewClient(c *junge.C, host string) *Client {
	certPath := os.Getenv("RADIO_CERT_PATH")
	if certPath == "" {
		certPath = "radio-cert.pem"
	}
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		c.CheckFailedf("Checker failed", "cannot read cert %s: %v", certPath, err)
	}
	certPool := x509.NewCertPool()
	if !certPool.AppendCertsFromPEM(certPEM) {
		c.CheckFailedf("Checker failed", "cannot parse cert %s", certPath)
	}
	tlsConfig := &tls.Config{
		RootCAs:    certPool,
		ServerName: "radiouzel.cup",
	}
	return &Client{
		c:    c,
		base: "https://" + host + ":8443",
		ua:   randomChoice(userAgents),
		http: &http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig:     tlsConfig,
				MaxIdleConns:        32,
				MaxIdleConnsPerHost: 32,
				IdleConnTimeout:     30 * time.Second,
			},
		},
	}
}

func (a *Client) SetAuth(login, pin string) {
	a.login, a.pin = login, pin
}

func (a *Client) do(method, path string, body []byte, authUser, authPin string) (int, []byte) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, a.base+path, rd)
	if err != nil {
		a.c.CheckFailedf("Checker failed", "build request: %v", err)
	}
	req.Host = "radiouzel.cup"
	req.Header.Set("User-Agent", a.ua)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9,en-US;q=0.8,en;q=0.7")
	req.Header.Set("Referer", playerOrigin+"/")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Pragma", "no-cache")
	req.Header.Set("Sec-Fetch-Dest", "empty")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", playerOrigin)
	}
	if strings.Contains(a.ua, "Chrome") || strings.Contains(a.ua, "Edg/") {
		req.Header.Set("Sec-CH-UA", `"Chromium";v="125", "Google Chrome";v="125", "Not.A/Brand";v="24"`)
		req.Header.Set("Sec-CH-UA-Mobile", "?0")
		req.Header.Set("Sec-CH-UA-Platform", `"Windows"`)
	}
	if authUser != "" {
		req.SetBasicAuth(authUser, authPin)
	}
	resp, err := a.http.Do(req)
	if err != nil {
		a.c.Downf("Service is down", "%v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		a.c.Downf("Service is down", "read body: %v", err)
	}
	return resp.StatusCode, data
}

func (a *Client) json(method, path string, body []byte, authUser, authPin string) map[string]any {
	return a.jsonOpt(method, path, body, authUser, authPin, false)
}

func (a *Client) jsonFlag(method, path string, body []byte, authUser, authPin string) map[string]any {
	return a.jsonOpt(method, path, body, authUser, authPin, true)
}

func (a *Client) jsonOpt(method, path string, body []byte, authUser, authPin string, flag bool) map[string]any {
	code, data := a.do(method, path, body, authUser, authPin)
	if code >= 500 {
		a.c.Downf("Service is down", "%s %s -> %d", method, path, code)
	}
	if flag && code == 404 {
		a.c.Corruptf("Flag was corrupted", "%s %s -> 404: flag lost", method, path)
	}
	if code >= 400 {
		a.c.Mumblef("Service is broken", "%s %s -> %d: %s", method, path, code, snippet(data))
	}
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		a.c.Mumblef("Service is broken", "%s %s: bad json: %v", method, path, err)
	}
	return v
}

func (a *Client) Health() {
	v := a.json("GET", "/api/health", nil, "", "")
	if v["status"] != "ok" {
		a.c.Mumblef("Service is unhealthy", "health status=%v", v["status"])
	}
}

func (a *Client) Index() {
	var code int
	var data []byte
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequest(http.MethodGet, a.base+"/", nil)
		if err != nil {
			a.c.CheckFailedf("Checker failed", "build index request: %v", err)
		}
		req.Host = "radiouzel.cup"
		req.Header.Set("User-Agent", a.ua)
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
		req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9,en-US;q=0.8,en;q=0.7")
		req.Header.Set("Referer", playerOrigin+"/")
		req.Header.Set("Sec-Fetch-Dest", "document")
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Sec-Fetch-User", "?1")
		req.Header.Set("Upgrade-Insecure-Requests", "1")
		resp, err := a.http.Do(req)
		if err != nil {
			if attempt == 0 {
				continue
			}
			a.c.Downf("Service is down", "index: %v", err)
		}
		code = resp.StatusCode
		data, _ = io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		break
	}
	if code != 200 || !strings.Contains(string(data), "РАДИОУЗЕЛ") {
		a.c.Mumblef("Frontend broken", "index -> %d: %s", code, snippet(data))
	}
}

func (a *Client) Count() (int, bool) {
	v := a.json("GET", "/api/count", nil, "", "")
	n, ok := v["users"].(float64)
	return int(n), ok
}

func (a *Client) Register() (string, string) {
	return a.RegisterWithPhone(playerPhone())
}

func (a *Client) RegisterWithPhone(phone string) (string, string) {
	login := playerLogin()
	pin := playerPin()
	body, _ := json.Marshal(map[string]string{"login": login, "pin": pin, "phone": phone})
	v := a.json("POST", "/api/register", body, "", "")
	if _, ok := v["id"]; !ok {
		a.c.Mumblef("Registration broken", "no id in response")
	}
	a.SetAuth(login, pin)
	a.phone = phone
	return login, pin
}

func (a *Client) Phone() string {
	return a.phone
}

type Message struct {
	Title string
	Audio []byte
}

func (a *Client) putMessage(title string, audio []byte, box string, user, pin string) string {
	req := map[string]any{
		"title":     title,
		"audio_b64": base64.StdEncoding.EncodeToString(audio),
	}
	if box != "" {
		req["box"] = box
	}
	body, _ := json.Marshal(req)
	v := a.json("POST", "/api/messages", body, user, pin)
	id, ok := v["id"].(string)
	if !ok || id == "" {
		a.c.Mumble("Messages broken", "no message id in response")
	}
	return id
}

func (a *Client) PutMessageTranscript(title, transcript string) string {
	req := map[string]any{
		"title":      title,
		"transcript": transcript,
		"audio_b64":  base64.StdEncoding.EncodeToString(randBytes(32 + randomInt(32))),
		"box":        playerBox(),
	}
	body, _ := json.Marshal(req)
	v := a.json("POST", "/api/messages", body, a.login, a.pin)
	id, ok := v["id"].(string)
	if !ok || id == "" {
		a.c.Mumble("Messages broken", "no message id in response")
	}
	return id
}

func (a *Client) PutMessage(title string, audio []byte) string {
	return a.putMessage(title, audio, "", a.login, a.pin)
}

func (a *Client) PutMessageAuth(user, pin, title string, audio []byte, box string) string {
	return a.putMessage(title, audio, box, user, pin)
}

func (a *Client) getMessage(id, user, pin string) Message {
	v := a.jsonFlag("GET", "/api/messages/"+id, nil, user, pin)
	title, _ := v["title"].(string)
	audioB64, _ := v["audio_b64"].(string)
	audio, err := base64.StdEncoding.DecodeString(audioB64)
	if err != nil {
		a.c.Mumblef("Messages broken", "bad audio base64: %v", err)
	}
	return Message{Title: title, Audio: audio}
}

func (a *Client) GetMessage(id string) Message {
	return a.getMessage(id, a.login, a.pin)
}

func (a *Client) GetMessageAuth(user, pin, id string) Message {
	return a.getMessage(id, user, pin)
}

func (a *Client) GetMessageTranscript(id string) string {
	v := a.jsonFlag("GET", "/api/messages/"+id+"/transcript", nil, a.login, a.pin)
	transcript, _ := v["transcript"].(string)
	return transcript
}

func (a *Client) GetMessageTranscriptAuth(user, pin, id string) string {
	v := a.jsonFlag("GET", "/api/messages/"+id+"/transcript", nil, user, pin)
	transcript, _ := v["transcript"].(string)
	return transcript
}

func (a *Client) PutRawRVM(rvm []byte) []string {
	body, _ := json.Marshal(map[string]string{"rvm_b64": base64.StdEncoding.EncodeToString(rvm)})
	v := a.json("POST", "/api/messages", body, a.login, a.pin)
	idsAny, ok := v["ids"].([]any)
	if !ok {
		a.c.Mumble("Ingest broken", "no ids in response")
	}
	ids := make([]string, 0, len(idsAny))
	for _, x := range idsAny {
		s, _ := x.(string)
		ids = append(ids, s)
	}
	return ids
}

type InboxItem struct {
	ID    string
	Title string
}

func (a *Client) Inbox(box string) []InboxItem {
	v := a.json("GET", "/api/inbox?box="+url.QueryEscape(box), nil, a.login, a.pin)
	itemsAny, ok := v["items"].([]any)
	if !ok {
		a.c.Mumble("Inbox broken", "no items in response")
	}
	out := make([]InboxItem, 0, len(itemsAny))
	for _, x := range itemsAny {
		m, _ := x.(map[string]any)
		id, _ := m["id"].(string)
		title, _ := m["title"].(string)
		out = append(out, InboxItem{ID: id, Title: title})
	}
	return out
}

func (a *Client) InboxAudio(box, id string) []byte {
	code, data := a.do("GET", "/api/inbox/"+id+"/audio?box="+url.QueryEscape(box), nil, a.login, a.pin)
	if code != 200 {
		a.c.Mumblef("Inbox broken", "audio -> %d", code)
	}
	return data
}

func (a *Client) BadSchedule() {
	size := 32<<10 + randomInt(96<<10)
	req, _ := http.NewRequest("POST", a.base+"/api/schedule/upload", bytes.NewReader(randBytes(size)))
	req.SetBasicAuth(a.login, a.pin)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := a.http.Do(req)
	if err != nil {
		a.c.Downf("Service is down", "schedule upload: %v", err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 400 {
		a.c.Mumblef("Schedule broken", "invalid schedule was accepted: %d", resp.StatusCode)
	}
}

func (a *Client) UploadSchedule(plst []byte) {
	req, _ := http.NewRequest("POST", a.base+"/api/schedule/upload", bytes.NewReader(plst))
	req.SetBasicAuth(a.login, a.pin)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := a.http.Do(req)
	if err != nil {
		a.c.Downf("Service is down", "schedule upload: %v", err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != 201 {
		a.c.Mumblef("Schedule broken", "valid .plst rejected: %d", resp.StatusCode)
	}
}

func (a *Client) PutSchedule(plst []byte) (string, string) {
	req, _ := http.NewRequest("POST", a.base+"/api/schedule/upload", bytes.NewReader(plst))
	req.SetBasicAuth(a.login, a.pin)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := a.http.Do(req)
	if err != nil {
		a.c.Downf("Service is down", "schedule upload: %v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != 201 {
		a.c.Mumblef("Schedule broken", "valid .plst rejected: %d: %s", resp.StatusCode, snippet(data))
	}
	var v struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		a.c.Mumblef("Schedule broken", "bad json: %v", err)
	}
	return v.ID, v.Title
}

func (a *Client) GetSchedule(id string) []byte {
	v := a.jsonFlag("GET", "/api/schedule/"+url.PathEscape(id), nil, a.login, a.pin)
	bodyB64, _ := v["body_b64"].(string)
	body, err := base64.StdEncoding.DecodeString(bodyB64)
	if err != nil {
		a.c.Mumblef("Schedule broken", "bad body base64: %v", err)
	}
	return body
}

func (a *Client) ScheduleList() []string {
	v := a.json("GET", "/api/schedule", nil, a.login, a.pin)
	itemsAny, ok := v["items"].([]any)
	if !ok {
		a.c.Mumble("Schedule broken", "no schedule list")
	}
	out := make([]string, 0, len(itemsAny))
	for _, x := range itemsAny {
		m, _ := x.(map[string]any)
		id, _ := m["id"].(string)
		out = append(out, id)
	}
	return out
}

func (a *Client) GetScheduleAuth(user, pin string, id string) []byte {
	v := a.jsonFlag("GET", "/api/schedule/"+url.PathEscape(id), nil, user, pin)
	bodyB64, _ := v["body_b64"].(string)
	body, err := base64.StdEncoding.DecodeString(bodyB64)
	if err != nil {
		a.c.Mumblef("Schedule broken", "bad body base64: %v", err)
	}
	return body
}

func (a *Client) PutIdent(flag string) string {
	code, data := a.do("POST", "/api/ident", []byte(flag), a.login, a.pin)
	if code != 200 {
		a.c.Mumblef("Ident broken", "put -> %d: %s", code, snippet(data))
	}
	var v struct {
		RawIdent string `json:"raw_ident"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		a.c.Mumblef("Ident broken", "bad json: %v", err)
	}
	return v.RawIdent
}

func (a *Client) PutAir(title string, audio []byte) (string, int) {
	body, _ := json.Marshal(map[string]string{
		"title":     title,
		"audio_b64": base64.StdEncoding.EncodeToString(audio),
	})
	code, data := a.do("POST", "/api/air", body, a.login, a.pin)
	if code != 200 {
		a.c.Mumblef("Air broken", "put -> %d: %s", code, snippet(data))
	}
	var v struct {
		Title string `json:"title"`
		Size  int    `json:"size"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		a.c.Mumblef("Air broken", "bad json: %v", err)
	}
	return v.Title, v.Size
}

func (a *Client) GetAir() (string, int) {
	v := a.jsonFlag("GET", "/api/air", nil, a.login, a.pin)
	title, _ := v["title"].(string)
	size, _ := v["size"].(float64)
	return title, int(size)
}

func (a *Client) PutStation(name, ident string) string {
	body, _ := json.Marshal(map[string]string{"name": name, "ident": ident})
	code, data := a.do("POST", "/api/station", body, a.login, a.pin)
	if code != 201 {
		a.c.Mumblef("Station broken", "put -> %d: %s", code, snippet(data))
	}
	var v struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		a.c.Mumblef("Station broken", "bad json: %v", err)
	}
	return v.Name
}

func (a *Client) GetStation(name string) string {
	v := a.jsonFlag("GET", "/api/station/"+url.PathEscape(name), nil, a.login, a.pin)
	s, _ := v["ident"].(string)
	return s
}

func (a *Client) SetStationLabel(name, label string) {
	body, _ := json.Marshal(map[string]string{"label": label})
	code, data := a.do("POST", "/api/station/"+url.PathEscape(name)+"/label", body, a.login, a.pin)
	if code != 200 {
		a.c.Mumblef("Station broken", "label put -> %d: %s", code, snippet(data))
	}
}

func (a *Client) GetStationLabel(name string) string {
	v := a.jsonFlag("GET", "/api/station/"+url.PathEscape(name), nil, a.login, a.pin)
	s, _ := v["label"].(string)
	return s
}

func (a *Client) Stations() []string {
	v := a.json("GET", "/api/stations", nil, a.login, a.pin)
	itemsAny, ok := v["items"].([]any)
	if !ok {
		a.c.Mumble("Station broken", "no station list")
	}
	out := make([]string, 0, len(itemsAny))
	for _, x := range itemsAny {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

func (a *Client) TuneStation(name, profile string, block int) []byte {
	body, _ := json.Marshal(map[string]any{"profile": profile, "block": block})
	v := a.json("POST", "/api/station/"+url.PathEscape(name)+"/tune", body, a.login, a.pin)
	s, _ := v["telemetry_b64"].(string)
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != 16 {
		a.c.Mumblef("Station broken", "bad telemetry: %v", err)
	}
	return b
}

func (a *Client) Onair() string {
	v := a.json("GET", "/api/ident", nil, a.login, a.pin)
	s, _ := v["onair"].(string)
	return s
}

func (a *Client) IdentLen() int {
	v := a.json("GET", "/api/ident", nil, a.login, a.pin)
	n, _ := v["ident_len"].(float64)
	return int(n)
}

type Stats struct {
	State    int
	UptimeMS uint64
	PadHex   string
}

func (a *Client) Stats() Stats {
	v := a.json("GET", "/api/stats", nil, a.login, a.pin)
	state, _ := v["state"].(float64)
	uptime, _ := v["uptime_ms"].(float64)
	pad, _ := v["pad_hex"].(string)
	return Stats{State: int(state), UptimeMS: uint64(uptime), PadHex: pad}
}

func (a *Client) PutDirective(note, keywords string) int {
	body, _ := json.Marshal(map[string]string{"content": note, "keywords": keywords})
	v := a.json("POST", "/api/directives", body, a.login, a.pin)
	id, _ := v["id"].(float64)
	if id == 0 {
		a.c.Mumble("Directive broken", "no id in response")
	}
	return int(id)
}

func (a *Client) GetDirective(id int) string {
	v := a.jsonFlag("GET", fmt.Sprintf("/api/directives/%d", id), nil, a.login, a.pin)
	note, _ := v["content"].(string)
	return note
}

func (a *Client) SearchDirectives(query string) map[string]any {
	v := a.json("GET", "/api/directives/search?q="+url.QueryEscape(query), nil, a.login, a.pin)
	return v
}

func (a *Client) GetDirectiveAuth(user, pin string, id int) string {
	v := a.jsonFlag("GET", fmt.Sprintf("/api/directives/%d", id), nil, user, pin)
	note, _ := v["content"].(string)
	return note
}

func randText(n int) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, n)
	for i := range b {
		idx, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			idx = big.NewInt(0)
		}
		b[i] = alphabet[idx.Int64()]
	}
	return string(b)
}

func randomInt(max int) int {
	if max <= 0 {
		return 0
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0
	}
	return int(n.Int64())
}

func randomChoice[T any](items []T) T {
	return items[randomInt(len(items))]
}

var playerWords = []string{
	"operator", "listener", "abonent", "radio", "wave", "signal",
	"pulse", "voice", "music", "news", "station", "program",
}

func playerWord() string {
	return randomChoice(playerWords)
}

func playerLogin() string {
	return playerWord() + randDigits(3+randomInt(3))
}

func playerPin() string {
	return randDigits(4 + randomInt(3))
}

func playerPhone() string {
	return "9" + randDigits(9)
}

func playerBox() string {
	return "archive/" + playerWord() + randDigits(3)
}

func playerTitle() string {
	return playerWord() + " " + randDigits(3)
}

func playerNote() string {
	return playerWord() + " note " + randDigits(4)
}

func playerIdent() string {
	return playerWord() + "-" + randDigits(5)
}

func playerStationName() string {
	s := strings.ToUpper(playerWord()) + randDigits(16)
	return s[:16]
}

func playerBoundary() string {
	s := playerWord() + randDigits(32)
	return s[:32]
}

func randDigits(n int) string {
	const alphabet = "0123456789"
	b := make([]byte, n)
	for i := range b {
		idx, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			idx = big.NewInt(0)
		}
		b[i] = alphabet[idx.Int64()]
	}
	return string(b)
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func rngSeed() int64 {
	n, err := rand.Int(rand.Reader, big.NewInt(601))
	if err != nil {
		return 42
	}
	return n.Int64()
}

func hasPrefix(b, p []byte) bool {
	return len(b) >= len(p) && string(b[:len(p)]) == string(p)
}

func contains(b, sub []byte) bool { return bytes.Contains(b, sub) }

func containsID(items []InboxItem, id string) bool {
	for _, it := range items {
		if it.ID == id {
			return true
		}
	}
	return false
}

func snippet(b []byte) string {
	if len(b) > 256 {
		b = b[:256]
	}
	return string(b)
}
