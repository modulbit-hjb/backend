package hlas

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Piper calls a Piper HTTP server (piper1-gpl `python -m piper.http_server`):
// POST /synthesize with {"text", "length_scale"} returns a WAV (GET / is
// only its test page).
type Piper struct {
	URL    string
	Klient *http.Client
}

func NovyPiper(url string) *Piper {
	return &Piper{URL: strings.TrimRight(url, "/") + "/synthesize", Klient: &http.Client{Timeout: 2 * time.Minute}}
}

const maxWAV = 32 << 20

func (p *Piper) Syntetizuj(ctx context.Context, text string, lengthScale float64) ([]byte, error) {
	body, _ := json.Marshal(map[string]any{"text": text, "length_scale": lengthScale})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := p.Klient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("piper: %w", err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxWAV+1))
	if err != nil {
		return nil, fmt.Errorf("piper: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("piper: %s: %.200s", res.Status, b)
	}
	if len(b) > maxWAV {
		return nil, fmt.Errorf("piper: WAV over %d bytes", maxWAV)
	}
	if _, err := cistWAV(b); err != nil {
		return nil, fmt.Errorf("piper: %w", err)
	}
	return b, nil
}
