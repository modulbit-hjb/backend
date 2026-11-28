package hlas

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

// format is the part of a WAV "fmt " chunk that must match to join files.
type format struct {
	Kanaly     uint16
	Vzorkovani uint32
	Bity       uint16
}

type wav struct {
	format
	fmtChunk []byte
	pcm      []byte
}

// cistWAV reads a PCM WAV as Piper writes it (RIFF, "fmt " then "data").
func cistWAV(b []byte) (*wav, error) {
	if len(b) < 12 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, errors.New("not a WAV file")
	}
	var w wav
	for p := 12; p+8 <= len(b); {
		id, n := string(b[p:p+4]), int(binary.LittleEndian.Uint32(b[p+4:p+8]))
		start, end := p+8, p+8+n
		// A streamed WAV may leave the data size at 0 or 0xFFFFFFFF.
		if end > len(b) || end < start {
			end = len(b)
		}
		switch id {
		case "fmt ":
			if n < 16 || end-start < 16 {
				return nil, errors.New("WAV fmt chunk too short")
			}
			c := b[start:end]
			if tag := binary.LittleEndian.Uint16(c[0:2]); tag != 1 {
				return nil, fmt.Errorf("WAV is not PCM (format %d)", tag)
			}
			w.fmtChunk = c
			w.Kanaly = binary.LittleEndian.Uint16(c[2:4])
			w.Vzorkovani = binary.LittleEndian.Uint32(c[4:8])
			w.Bity = binary.LittleEndian.Uint16(c[14:16])
		case "data":
			if w.fmtChunk == nil {
				return nil, errors.New("WAV data before fmt")
			}
			w.pcm = b[start:end]
			return &w, nil
		}
		p = end + end%2 // chunks are word aligned
	}
	return nil, errors.New("WAV has no data chunk")
}

func (f format) bajtuZa(d time.Duration) int {
	ramec := int(f.Kanaly) * int(f.Bity) / 8
	return int(int64(f.Vzorkovani)*int64(d)/int64(time.Second)) * ramec
}

// delka is how long n bytes of PCM play.
func (f format) delka(n int) time.Duration {
	ramec := int(f.Kanaly) * int(f.Bity) / 8
	return time.Duration(int64(n/ramec) * int64(time.Second) / int64(f.Vzorkovani))
}

// Usek is one piece of a recording: its audio and the silence after it.
type Usek struct {
	Audio []byte
	Pauza time.Duration
}

// spojWAV joins recordings of the same format into one WAV, with silence
// after each piece, and returns where each piece starts. Piper's output for
// one voice always has one format.
func spojWAV(useky []Usek) ([]byte, []time.Duration, error) {
	if len(useky) == 0 {
		return nil, nil, errors.New("nothing to join")
	}
	od := make([]time.Duration, len(useky))
	var prvni *wav
	var pcm bytes.Buffer
	for i, u := range useky {
		w, err := cistWAV(u.Audio)
		if err != nil {
			return nil, nil, fmt.Errorf("piece %d: %w", i, err)
		}
		if prvni == nil {
			prvni = w
		} else if w.format != prvni.format {
			return nil, nil, fmt.Errorf("piece %d: WAV format %+v differs from %+v", i, w.format, prvni.format)
		}
		od[i] = prvni.delka(pcm.Len())
		pcm.Write(w.pcm)
		if u.Pauza > 0 && i < len(useky)-1 {
			pcm.Write(make([]byte, prvni.bajtuZa(u.Pauza)))
		}
	}
	var out bytes.Buffer
	out.Grow(44 + pcm.Len())
	le := binary.LittleEndian
	out.WriteString("RIFF")
	binary.Write(&out, le, uint32(4+8+len(prvni.fmtChunk)+8+pcm.Len()))
	out.WriteString("WAVEfmt ")
	binary.Write(&out, le, uint32(len(prvni.fmtChunk)))
	out.Write(prvni.fmtChunk)
	out.WriteString("data")
	binary.Write(&out, le, uint32(pcm.Len()))
	out.Write(pcm.Bytes())
	return out.Bytes(), od, nil
}
