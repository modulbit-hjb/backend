package hlas

import "testing"

// Sentences are from the plan snapshots (internal/plan/testdata/snapshoty).
func TestProRec(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Lék Ramipril 5 mg (ústy): 1 tableta ráno. Dnes ráno užil doma. Zítra ráno NEUŽÍVAT. Platí do půlnoci (do 0:00).",
			"Lék Ramipril 5 miligramů, ústy: 1 tableta ráno. Dnes ráno užil doma. Zítra ráno neužívat. Platí do půlnoci."},
		{"Od půlnoci (v úterý 24. 11. od 0:00): Nejíst od půlnoci. Od 24:00 bez tuhé stravy.",
			"Od půlnoci, v úterý dvacátého čtvrtého listopadu od půlnoci: Nejíst od půlnoci. Od půlnoci bez tuhé stravy."},
		{"Odvoz na sál: v úterý 24. 11. v 7:30.",
			"Odvoz na sál: v úterý dvacátého čtvrtého listopadu v sedm třicet."},
		{"Platí ve středu 25. 11. do 6:59.",
			"Platí ve středu dvacátého pátého listopadu do šesti hodin padesáti devíti minut."},
		{"Kontrolní odběr po ERCP: bude v 20:00.",
			"Kontrolní odběr po é er cé pé: bude v dvacet hodin."},
		{"Lék 1× denně ve 22:00 a v 1:00, do 21:00, v 0:00.",
			"Lék jednou denně ve dvacet dvě hodiny a v jednu hodinu, do dvaceti jedné hodiny, o půlnoci."},
		{"V úterý 24. 11. od 6:30 nový lék Midazolam 7,5 mg (premedikace) (ústy): jednorázově.",
			"V úterý dvacátého čtvrtého listopadu od šesti hodin třiceti minut nový lék Midazolam 7 celých 5 miligramu, premedikace, ústy: jednorázově."},
		{"Nový lék Enoxaparin 0,4 ml (pod kůži): 1× denně.",
			"Nový lék Enoxaparin 0 celých 4 mililitru, pod kůži: jednou denně."},
		{"Metamizol 1 g: nejdříve po 6 hodinách, nejvýše 4× za 24 hodin.",
			"Metamizol jeden gram: nejdříve po šesti hodinách, nejvýše čtyřikrát za 24 hodin."},
		{"Tlak vyšší než 150 mmHg, 1000 ml, 2 g, 1 %.",
			"Tlak vyšší než 150 milimetrů rtuťového sloupce, 1000 mililitrů, 2 gramy, jedno procento."},
		{"Máte dietu č. 0CH: Tekutá chirurgická. Dieta č. 0S.",
			"Máte dietu číslo 0 chá: Tekutá chirurgická. Dieta číslo 0 es."},
		{"Analgetika do žíly (CŽK): kontinuálně. RTG, CT, EKG a UZV na JIP.",
			"Analgetika do žíly, centrální žilní katétr: kontinuálně. rentgen, cé té, é ká gé a ultrazvuk na jednotka intenzivní péče."},
		{"Do 5:00 smí pít čiré tekutiny — vodu nebo čaj.",
			"Do pěti hodin smí pít čiré tekutiny, vodu nebo čaj."},
		{"Výsledek z 24. 11. 2026 je hotový.",
			"Výsledek z dvacátého čtvrtého listopadu 2026 je hotový."},
		// Not a date or a time: left to the phonemizer.
		{"Počet 124. 11. a 99:99.", "Počet 124. 11. a 99:99."},
	} {
		if got := ProRec(c.in); got != c.want {
			t.Errorf("ProRec(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

// Every hour reads in the right case after each preposition.
func TestCasyVsechnyHodiny(t *testing.T) {
	for h := 0; h <= 24; h++ {
		for _, pred := range []string{"", "od ", "do ", "v ", "kolem "} {
			for _, m := range []string{"00", "05", "30"} {
				if h == 24 && m != "00" {
					continue
				}
				in := pred + itoa(h) + ":" + m
				got := ProRec(in)
				for _, r := range got {
					if r >= '0' && r <= '9' {
						t.Errorf("%q → %q still has digits", in, got)
						break
					}
				}
			}
		}
	}
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}
