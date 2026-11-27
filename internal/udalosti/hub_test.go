package udalosti

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPosliJenOdberatelumKanalu(t *testing.T) {
	h := NewHub()
	a, cancelA := h.Odebirej(KanalSestra)
	b, cancelB := h.Odebirej(KanalPacienta("x"))
	defer cancelA()
	defer cancelB()

	h.Posli(KanalSestra, Udalost{Typ: "upozorneni"})
	if u := <-a; u.Typ != "upozorneni" {
		t.Errorf("got %+v", u)
	}
	select {
	case u := <-b:
		t.Errorf("patient channel got a nurse event: %+v", u)
	default:
	}
}

func TestPomalyOdberatelOdpojen(t *testing.T) {
	h := NewHub()
	ch, cancel := h.Odebirej(KanalSestra)
	defer cancel()
	for range buffer + 1 {
		h.Posli(KanalSestra, Udalost{Typ: "x"})
	}
	n := 0
	for range ch {
		n++
	}
	if n != buffer || h.Pocet(KanalSestra) != 0 {
		t.Errorf("want buffer drained then closed, got %d events, %d subscribers", n, h.Pocet(KanalSestra))
	}
	cancel() // second cancel after drop must not panic
}

func TestStream(t *testing.T) {
	h := NewHub()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.Stream(w, r, KanalPacienta("p1"), nil, nil)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	rd := bufio.NewReader(resp.Body)
	read := func() string {
		var lines []string
		for {
			l, err := rd.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if l == "\n" {
				return strings.Join(lines, "")
			}
			lines = append(lines, l)
		}
	}
	if got := read(); !strings.Contains(got, "event: pripojeno") {
		t.Fatalf("first event: %q", got)
	}
	for h.Pocet(KanalPacienta("p1")) == 0 {
		time.Sleep(time.Millisecond)
	}
	h.Posli(KanalPacienta("p1"), Udalost{Typ: "plan", Data: map[string]string{"plan_id": "abc"}})
	if got := read(); got != "event: plan\ndata: {\"typ\":\"plan\",\"data\":{\"plan_id\":\"abc\"}}\n" {
		t.Errorf("event: %q", got)
	}
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for h.Pocet(KanalPacienta("p1")) != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if h.Pocet(KanalPacienta("p1")) != 0 {
		t.Error("subscriber not removed after client left")
	}
}
