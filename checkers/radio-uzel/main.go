package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"

	junge "github.com/skipper-ad/junge-checkers"
)

const (
	vulnMessages = 1
	vulnPhone    = 2
	vulnRvm      = 3
	vulnStation  = 4
	vulnSecret   = 5
)

func main() {
	junge.Main(junge.Handler{
		Config: junge.CheckerInfo{
			Vulns:      5,
			Timeout:    30,
			AttackData: false,
			Puts:       5,
			Gets:       5,
		},
		CheckFunc: check,
		PutFunc: func(c *junge.C, req junge.PutRequest) {
			api := NewClient(c, req.Host)
			switch req.Vuln {
			case vulnMessages:
				login, pin := api.Register()
				id := api.PutMessageAuth(login, pin, req.Flag, nil, "")
				c.OK(fmt.Sprintf("%s:%s:%s", login, pin, id))
			case vulnPhone:
				login, pin := api.RegisterWithPhone(playerPhone())
				id := api.PutMessageTranscript("phone request", req.Flag)
				c.OK(fmt.Sprintf("%s:%s:%s:%s", login, pin, api.Phone(), id))
			case vulnRvm:
				login, pin := api.Register()
				sid, _ := api.PutSchedule(buildPLST(req.Flag))
				c.OK(fmt.Sprintf("%s:%s:%s", login, pin, sid))
			case vulnStation:
				login, pin := api.Register()
				name := randText(16)
				api.PutStation(name, req.Flag)
				c.OK(fmt.Sprintf("%s:%s:%s", login, pin, name))
			case vulnSecret:
				login, pin := api.Register()
				id := api.PutDirective(req.Flag, playerWord())
				c.OK(fmt.Sprintf("%s:%s:%d", login, pin, id))
			default:
				c.CheckFailedf("Checker failed", "unknown vuln %d", req.Vuln)
			}
		},
		GetFunc: func(c *junge.C, req junge.GetRequest) {
			api := NewClient(c, req.Host)
			switch req.Vuln {
			case vulnMessages:
				parts := strings.SplitN(req.FlagID, ":", 3)
				if len(parts) != 3 {
					c.Corruptf("Flag was corrupted", "bad flag_id %q", req.FlagID)
				}
				msg := api.GetMessageAuth(parts[0], parts[1], parts[2])
				if msg.Title != req.Flag {
					c.Corruptf("Flag was corrupted", "stored=%q expected=%q", msg.Title, req.Flag)
				}
				c.OK("OK")
			case vulnPhone:
				parts := strings.SplitN(req.FlagID, ":", 4)
				if len(parts) != 4 {
					c.Corruptf("Flag was corrupted", "bad flag_id %q", req.FlagID)
				}
				transcript := api.GetMessageTranscriptAuth(parts[0], parts[1], parts[3])
				if transcript != req.Flag {
					c.Corruptf("Flag was corrupted", "stored=%q expected=%q", transcript, req.Flag)
				}
				c.OK("OK")
			case vulnRvm:
				parts := strings.SplitN(req.FlagID, ":", 3)
				if len(parts) != 3 {
					c.Corruptf("Flag was corrupted", "bad flag_id %q", req.FlagID)
				}
				body := api.GetScheduleAuth(parts[0], parts[1], parts[2])
				if !bytes.Contains(body, []byte(req.Flag)) {
					c.Corruptf("Flag was corrupted", "stored=%q expected=%q", string(body), req.Flag)
				}
				c.OK("OK")
			case vulnStation:
				parts := strings.SplitN(req.FlagID, ":", 3)
				if len(parts) != 3 {
					c.Corruptf("Flag was corrupted", "bad flag_id %q", req.FlagID)
				}
				api.SetAuth(parts[0], parts[1])
				ident := api.GetStation(parts[2])
				if ident != req.Flag {
					c.Corruptf("Station flag was corrupted", "stored=%q expected=%q", ident, req.Flag)
				}
				c.OK("OK")
			case vulnSecret:
				parts := strings.SplitN(req.FlagID, ":", 3)
				if len(parts) != 3 {
					c.Corruptf("Flag was corrupted", "bad flag_id %q", req.FlagID)
				}
				id, err := strconv.Atoi(parts[2])
				if err != nil {
					c.Corruptf("Flag was corrupted", "bad directive id in %q", req.FlagID)
				}
				note := api.GetDirectiveAuth(parts[0], parts[1], id)
				if note != req.Flag {
					c.Corruptf("Flag was corrupted", "stored=%q expected=%q", note, req.Flag)
				}
				c.OK("OK")
			default:
				c.CheckFailedf("Checker failed", "unknown vuln %d", req.Vuln)
			}
		},
	})
}

func check(c *junge.C, host string) {
	api := NewClient(c, host)

	api.Index()
	api.Health()
	stats := api.Stats()
	if stats.State != 2 || stats.UptimeMS <= 0 || len(stats.PadHex) != 48 {
		c.Mumblef("Broken telemetry", "stats=%+v", stats)
	}
	if n, ok := api.Count(); !ok || n < 0 {
		c.Mumble("Count broken", "user count is missing or negative")
	}

	login, pin := api.Register()
	title := playerTitle()
	audio := randBytes(220 + randomInt(180))
	id := api.PutMessageAuth(login, pin, title, audio, playerBox())
	msg := api.GetMessageAuth(login, pin, id)
	if msg.Title != title || string(msg.Audio) != string(audio) {
		c.Mumble("Message round-trip broken", "title/audio mismatch after put/get")
	}

	transcript := playerNote()
	tid := api.PutMessageTranscript(playerTitle(), transcript)
	if api.GetMessageTranscript(tid) != transcript {
		c.Mumble("Message transcript broken", "transcript mismatch")
	}

	boundary := playerBoundary()
	bid := api.PutMessageAuth(login, pin, boundary, audio, playerBox())
	bmsg := api.GetMessageAuth(login, pin, bid)
	if bmsg.Title != boundary || len(bmsg.Title) != 32 {
		c.Mumble("Boundary title broken", "title_len=32 was not preserved")
	}

	rvm := buildRVM([]byte(boundary), audio, login)
	ids := api.PutRawRVM(rvm)
	if len(ids) != 1 {
		c.Mumblef("Ingest broken", "expected 1 ingested message, got %d", len(ids))
	}
	imsg := api.GetMessage(ids[0])
	if imsg.Title != boundary || string(imsg.Audio) != string(audio) {
		c.Mumble("Ingest broken", "ingested .rvm is not byte-compatible")
	}

	box := playerBox()
	nid := api.PutMessageAuth(login, pin, title, audio, box)
	items := api.Inbox(box)
	if !containsID(items, nid) {
		c.Mumble("Inbox broken", "nested box message not listed")
	}
	audioRaw := api.InboxAudio(box, nid)
	if !hasPrefix(audioRaw, []byte("RVM1")) {
		c.Mumble("Inbox broken", "inbox audio is not an .rvm container")
	}

	api.BadSchedule()
	api.Health()

	api.UploadSchedule(buildPLST(playerTitle()))
	api.Health()

	scheduleBody := buildPLST(playerTitle())
	sid, _ := api.PutSchedule(scheduleBody)
	if !bytes.Contains(api.GetSchedule(sid), scheduleBody[15:79]) {
		c.Mumble("Schedule broken", "schedule body mismatch")
	}
	if len(api.ScheduleList()) == 0 {
		c.Mumble("Schedule broken", "schedule list is empty")
	}

	ident := playerIdent()
	api.PutIdent(ident)
	if api.IdentLen() <= 0 {
		c.Mumble("Ident broken", "ident length is not positive")
	}
	onair := api.Onair()
	if onair == "" {
		c.Mumble("Ident broken", "on-air ident is empty")
	}

	airTitle := playerTitle()
	airAudio := buildWAV(120 + randomInt(180))
	putTitle, putSize := api.PutAir(airTitle, airAudio)
	if putTitle != airTitle || putSize != len(airAudio) {
		c.Mumble("Air broken", "air put mismatch")
	}
	getTitle, getSize := api.GetAir()
	if getTitle == "" || getSize < 44 {
		c.Mumble("Air broken", "air get mismatch")
	}

	stationName := playerStationName()
	stationIdent := playerIdent()
	if api.PutStation(stationName, stationIdent) != stationName {
		c.Mumble("Station broken", "station put mismatch")
	}
	if api.GetStation(stationName) != stationIdent {
		c.Mumble("Station broken", "station round-trip mismatch")
	}
	stationLabel := playerTitle()
	api.SetStationLabel(stationName, stationLabel)
	if api.GetStationLabel(stationName) != stationLabel || stationLabel == stationName {
		c.Mumble("Station broken", "station label did not change")
	}
	if len(api.Stations()) == 0 {
		c.Mumble("Station broken", "station list is empty")
	}
	profile := fmt.Sprintf("%x", randBytes(16))
	block := randomInt(8)
	if len(api.TuneStation(stationName, profile, block)) != 16 {
		c.Mumble("Station broken", "telemetry size mismatch")
	}
	api.SIPProbe(api.Phone())

	keyword := playerWord()
	note := playerNote()
	directiveID := api.PutDirective(note, keyword)
	if api.GetDirective(directiveID) != note {
		c.Corrupt("Secret locker broken", "secret round-trip mismatch")
	}
	search := api.SearchDirectives(keyword)
	searchItems, ok := search["items"].([]any)
	if !ok || len(searchItems) == 0 {
		c.Mumble("Directive search broken", "no search results")
	}
	foundDirective := false
	for _, item := range searchItems {
		m, ok := item.(map[string]any)
		if !ok {
			c.Mumble("Directive search broken", "bad item format")
		}
		id, _ := m["id"].(float64)
		if int(id) != directiveID {
			continue
		}
		noteB64, _ := m["note_b64"].(string)
		if noteB64 == "" {
			c.Mumble("Directive search broken", "empty note_b64")
		}
		foundDirective = true
		break
	}
	if !foundDirective {
		c.Mumble("Directive search broken", "created directive not found")
	}

	c.OK("OK")
}

func buildRVM(title, audio []byte, caller string) []byte {
	indexOff := 4 + 4 + 4
	msgOff := indexOff + 29
	out := make([]byte, msgOff+len(title)+2+len(audio))
	copy(out, "RVM1")
	binary.LittleEndian.PutUint32(out[4:], 1)
	binary.LittleEndian.PutUint32(out[8:], uint32(indexOff))
	idx := out[indexOff:]
	binary.LittleEndian.PutUint32(idx, uint32(msgOff))
	idx[4] = byte(len(title))
	copy(idx[5:], caller)
	binary.LittleEndian.PutUint32(idx[25:], uint32(len(title)+2+len(audio)))
	msg := out[msgOff:]
	copy(msg, title)
	binary.LittleEndian.PutUint16(msg[len(title):], uint16(len(audio)))
	copy(msg[len(title)+2:], audio)
	return out
}

func buildPLST(title string) []byte {
	out := make([]byte, 7+82)
	copy(out, "PLST")
	out[4] = 1
	binary.LittleEndian.PutUint16(out[5:], 1)
	r := out[7:]
	binary.LittleEndian.PutUint32(r[0:], 0)
	binary.LittleEndian.PutUint32(r[4:], 60)
	copy(r[8:], title)
	r[72] = 0
	r[73] = 1
	binary.LittleEndian.PutUint32(r[74:], 0)
	binary.LittleEndian.PutUint32(r[78:], 0)
	return out
}

func buildWAV(size int) []byte {
	out := make([]byte, 44+size)
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], 36)
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1)
	binary.LittleEndian.PutUint16(out[22:24], 1)
	binary.LittleEndian.PutUint32(out[24:28], 8000)
	binary.LittleEndian.PutUint32(out[28:32], 8000)
	binary.LittleEndian.PutUint16(out[32:34], 1)
	binary.LittleEndian.PutUint16(out[34:36], 8)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(size))
	copy(out[44:], randBytes(size))
	return out
}
