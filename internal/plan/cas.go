package plan

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata" // distroless image has no zoneinfo
)

var prague = mustLoc("Europe/Prague")

func mustLoc(name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return l
}

// Accusative forms for "v pondělí", "ve středu"…
var dnyV = [...]string{"v neděli", "v pondělí", "v úterý", "ve středu", "ve čtvrtek", "v pátek", "v sobotu"}

func stejnyDen(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

func hodiny(t time.Time) string { return fmt.Sprintf("%d:%02d", t.Hour(), t.Minute()) }

// ZminujeCas reports whether text states the time of day of t ("7:30" but
// not inside "17:30"). Used to drop a structured time the nurse edited out.
func ZminujeCas(text string, t time.Time) bool {
	h := hodiny(t.In(prague))
	for i := 0; ; {
		j := strings.Index(text[i:], h)
		if j < 0 {
			return false
		}
		j += i
		if j == 0 || text[j-1] < '0' || text[j-1] > '9' {
			if k := j + len(h); k == len(text) || text[k] < '0' || text[k] > '9' {
				return true
			}
		}
		i = j + 1
	}
}

func den(t time.Time) string {
	return fmt.Sprintf("%s %d. %d.", dnyV[t.Weekday()], t.Day(), int(t.Month()))
}

// V formats a moment as an absolute time: "v 7:30", or "v úterý 24. 11. v 7:30"
// when it is not on the plan's day. Never relative ("za 2 hodiny").
func (b *builder) v(t time.Time) string {
	t = t.In(prague)
	if stejnyDen(t, b.ref) {
		return "v " + hodiny(t)
	}
	return den(t) + " v " + hodiny(t)
}

// Od formats the start of an ordinance: "od 14:00", "od půlnoci (v úterý 24. 11. od 0:00)".
func (b *builder) od(t time.Time) string {
	t = t.In(prague)
	switch {
	case stejnyDen(t, b.ref):
		return "od " + hodiny(t)
	case t.Hour() == 0 && t.Minute() == 0:
		return "od půlnoci (" + den(t) + " od 0:00)"
	default:
		return den(t) + " od " + hodiny(t)
	}
}

var rfc3339Prefix = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:Z|[+-]\d{2}:\d{2})`)

// casVTextu rewrites a leading RFC 3339 timestamp in free card text
// ("2026-11-22T07:00:00+01:00 doma") into readable form.
func (b *builder) casVTextu(s string) string {
	m := rfc3339Prefix.FindString(s)
	if m == "" {
		return s
	}
	t, err := time.Parse(time.RFC3339, m)
	if err != nil {
		return s
	}
	t = t.In(prague)
	return fmt.Sprintf("%d. %d. v %s%s", t.Day(), int(t.Month()), hodiny(t), s[len(m):])
}
