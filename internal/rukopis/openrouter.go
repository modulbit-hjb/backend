// Package rukopis reads photos of handwritten ordinace / dekurz sheets with a
// vision model (through OpenRouter) and turns the transcript into a patient
// card. The model only reads and classifies; ids, timestamps, texts and the
// card shape are built here, so every row on the paper ends up in the card
// exactly once with the time written on it.
package rukopis

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	VychoziURL   = "https://openrouter.ai/api/v1/chat/completions"
	VychoziModel = "anthropic/claude-haiku-5.5"
)

// Klient calls one model for both reading and conversion.
type Klient struct {
	URL   string
	Klic  string
	Model string
	HTTP  *http.Client
}

func New(klic, model string) *Klient {
	if model == "" {
		model = VychoziModel
	}
	return &Klient{URL: VychoziURL, Klic: klic, Model: model, HTTP: &http.Client{Timeout: 5 * time.Minute}}
}

// Cena is what the calls cost, as OpenRouter reports it.
type Cena struct {
	Vstup  int     `json:"vstup"`
	Vystup int     `json:"vystup"`
	USD    float64 `json:"usd"`
}

func (c *Cena) Pricti(d Cena) {
	c.Vstup += d.Vstup
	c.Vystup += d.Vystup
	c.USD += d.USD
}

type zprava struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type odpoved struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int     `json:"prompt_tokens"`
		CompletionTokens int     `json:"completion_tokens"`
		Cost             float64 `json:"cost"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Code    any    `json:"code"`
	} `json:"error"`
}

// JSON is zavolej for other packages (the child paraphrase uses the same
// OpenRouter client): one request whose answer must follow schema.
func (k *Klient) JSON(ctx context.Context, system string, uzivatel any, nazev string, schema map[string]any, maxTokens int, out any) (Cena, error) {
	return k.zavolej(ctx, system, uzivatel, nazev, schema, maxTokens, out)
}

// zavolej sends one request whose answer must follow schema and decodes it into out.
func (k *Klient) zavolej(ctx context.Context, system string, uzivatel any, nazev string, schema map[string]any, maxTokens int, out any) (Cena, error) {
	telo, err := json.Marshal(map[string]any{
		"model":    k.Model,
		"messages": []zprava{{Role: "system", Content: system}, {Role: "user", Content: uzivatel}},
		"response_format": map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"name": nazev, "strict": true, "schema": schema},
		},
		// Only route to providers that honour the schema.
		"provider":   map[string]any{"require_parameters": true},
		"usage":      map[string]any{"include": true},
		"max_tokens": maxTokens,
	})
	if err != nil {
		return Cena{}, err
	}
	var o odpoved
	for pokus := 0; ; pokus++ {
		o, err = k.posli(ctx, telo)
		if err == nil || !opakovat(err) || pokus == 3 {
			break
		}
		select {
		case <-ctx.Done():
			return Cena{}, ctx.Err()
		case <-time.After(time.Duration(3<<pokus) * time.Second):
		}
	}
	if err != nil {
		return Cena{}, err
	}
	cena := Cena{Vstup: o.Usage.PromptTokens, Vystup: o.Usage.CompletionTokens, USD: o.Usage.Cost}
	if o.Error != nil {
		return cena, fmt.Errorf("openrouter: %s", o.Error.Message)
	}
	if len(o.Choices) == 0 {
		return cena, errors.New("openrouter: empty answer")
	}
	if fr := o.Choices[0].FinishReason; fr != "" && fr != "stop" && fr != "end_turn" {
		return cena, fmt.Errorf("model stopped: %s", fr)
	}
	text := strings.TrimSpace(o.Choices[0].Message.Content)
	if strings.HasPrefix(text, "```") {
		text = strings.TrimSpace(strings.TrimPrefix(strings.Trim(text, "`"), "json"))
	}
	if err := json.Unmarshal([]byte(text), out); err != nil {
		return cena, fmt.Errorf("model answer is not the expected JSON: %w", err)
	}
	return cena, nil
}

type chybaHTTP struct {
	kod  int
	telo string
}

func (e *chybaHTTP) Error() string { return fmt.Sprintf("openrouter: HTTP %d: %s", e.kod, e.telo) }

func opakovat(err error) bool {
	var h *chybaHTTP
	if errors.As(err, &h) {
		switch h.kod {
		case 408, 429, 500, 502, 503, 504:
			return true
		}
		return false
	}
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

func (k *Klient) posli(ctx context.Context, telo []byte) (odpoved, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, k.URL, bytes.NewReader(telo))
	if err != nil {
		return odpoved{}, err
	}
	req.Header.Set("Authorization", "Bearer "+k.Klic)
	req.Header.Set("Content-Type", "application/json")
	resp, err := k.HTTP.Do(req)
	if err != nil {
		return odpoved{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return odpoved{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return odpoved{}, &chybaHTTP{kod: resp.StatusCode, telo: string(b[:min(len(b), 300)])}
	}
	var o odpoved
	if err := json.Unmarshal(b, &o); err != nil {
		return odpoved{}, fmt.Errorf("openrouter: %w", err)
	}
	return o, nil
}

// Schema helpers.

func s(popis string) map[string]any { return map[string]any{"type": "string", "description": popis} }

func enum(hodnoty ...string) map[string]any { return map[string]any{"type": "string", "enum": hodnoty} }

func pole(polozky map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": polozky}
}

func nul(schema map[string]any) map[string]any {
	return map[string]any{"anyOf": []any{schema, map[string]any{"type": "null"}}}
}

// obj makes a closed object with every property required, as strict mode wants.
func obj(props map[string]any) map[string]any {
	req := slices.Sorted(maps.Keys(props))
	return map[string]any{"type": "object", "additionalProperties": false, "properties": props, "required": req}
}
