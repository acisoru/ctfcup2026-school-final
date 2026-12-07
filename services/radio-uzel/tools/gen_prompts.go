package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
)

const rate = 8000

func writeWav(path string, samples []int16) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dataLen := len(samples) * 2
	fmt.Fprint(f, "RIFF")
	writeU32(f, uint32(36+dataLen))
	fmt.Fprint(f, "WAVEfmt ")
	writeU32(f, 16)
	writeU16(f, 1)
	writeU16(f, 1)
	writeU32(f, rate)
	writeU32(f, rate*2)
	writeU16(f, 2)
	writeU16(f, 16)
	fmt.Fprint(f, "data")
	writeU32(f, uint32(dataLen))
	for _, s := range samples {
		writeU16(f, uint16(s))
	}
	return nil
}

func writeU16(f *os.File, v uint16) { binaryWrite(f, []byte{byte(v), byte(v >> 8)}) }
func writeU32(f *os.File, v uint32) {
	binaryWrite(f, []byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)})
}
func binaryWrite(f *os.File, b []byte) { _, _ = f.Write(b) }

func tone(freq float64, ms int, gain float64) []int16 {
	n := rate * ms / 1000
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(gain * math.Sin(2*math.Pi*freq*float64(i)/rate) * 32767)
	}
	return out
}

func silence(ms int) []int16 { return make([]int16, rate*ms/1000) }

func appendAll(dst []int16, chunks ...[]int16) []int16 {
	for _, c := range chunks {
		dst = append(dst, c...)
	}
	return dst
}

func main() {
	dir := "deploy/sounds"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	for _, d := range []string{dir, filepath.Join(dir, "air")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			die(err)
		}
	}
	files := map[string][]int16{
		"menu.wav": appendAll(nil, tone(425, 180, .5), silence(120),
			tone(425, 180, .5), silence(120), tone(425, 380, .5), silence(200)),
		"record.wav": appendAll(nil, tone(950, 240, .4), silence(160), tone(700, 240, .4)),
		"pin.wav":    appendAll(nil, tone(600, 200, .4), silence(100), tone(500, 200, .4)),
		"granted.wav": appendAll(nil, tone(880, 150, .4), silence(80),
			tone(1175, 220, .4)),
		"goodbye.wav": appendAll(nil, tone(575, 350, .4), silence(120), tone(430, 420, .4)),
		"frequencies.wav": appendAll(nil, tone(770, 500, .35), silence(150),
			tone(1017, 500, .35)),
		"messageid.wav": appendAll(nil, tone(880, 180, .4), silence(100),
			tone(660, 220, .4)),
	}
	for name, samples := range files {
		if err := writeWav(filepath.Join(dir, name), samples); err != nil {
			die(err)
		}
	}
	air := appendAll(nil, silence(1000), tone(300, 750, .25), silence(4000))
	if err := writeWav(filepath.Join(dir, "air", "carrier.wav"), air); err != nil {
		die(err)
	}
}

func die(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
