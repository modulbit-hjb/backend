# API backendu

Popisuje, co backend umí teď. Endpointy, které ještě nejsou, mají u sebe číslo issue.
Ukázky odpovědí jsou z běžícího backendu se vzorovými pacienty (`scripts/seed.sh`), zkrácené.

## Obecně

- Základ: `http://127.0.0.1:8080` lokálně. Všechno kromě `/healthz` je pod `/api`.
- Tělo požadavků i odpovědí je JSON. Časy jsou RFC 3339 s posunem, např. `2026-11-23T16:30:00+01:00`.
- `id` pacienta, plánu a věty je UUID. `karta_id` (`FIKT-002`) je id z karty.
- Přihlášení sestry není (mimo zadání). Pole `kdo` / `schvalil` / `zadal` je jen jméno do auditu.
- Chyba vrací `{"error": "…"}`, u nevalidní karty navíc `"chyby": ["cesta.k.poli: popis", …]`.

| Kód | Kdy |
|---|---|
| 400 | špatný vstup (nevalidní karta, chybějící pole, neznámá událost u nového údaje) |
| 404 | pacient, plán, věta nebo zdroj neexistuje |
| 409 | akce nejde v aktuálním stavu (schválit už schválený plán, upravit větu schváleného plánu, archivovat archivovaného) |
| 422 | `?t=` u `stav` / `nahled` je před tím, než o pacientovi nemocnice ví (`pacient.znamo_od`) |

## Jak to spolu souvisí

1. Sestra nahraje kartu → vznikne pacient a **koncept** plánu pro jeho simulovaný čas.
2. Sestra koncept projde, případně opraví věty, a **schválí** ho.
3. Pacient vidí vždy jen **poslední schválený** plán.
4. Posun simulovaného času, nový údaj nebo nová verze karty plán přepočítá:
   - obsah se nezměnil → nic se neschvaluje (`beze_zmeny`),
   - změnil se → nový koncept s větami „co se změnilo“ (`oblast: "zmena"`); pacient do schválení vidí „Váš plán se mění, zeptejte se sestry“.

## Sestra

### `GET /api/pacienti`

Aktivní pacienti. `?archiv=1` vrátí archivované. Pacienti s otevřeným „je mi zle“ jsou první, pak podle pokoje.

```json
{"pacienti": [{
  "id": "94b12ec3-…",
  "karta_id": "FIKT-001",
  "jmeno": "Jan Novák",
  "pokoj": "12",
  "sim_cas": "2026-11-23T10:50:00+01:00",
  "verze_karty": 1,
  "stav_planu": "ceka_na_schvaleni",
  "koncept_id": "e4f76695-…",
  "schvaleno_at": null,
  "upozorneni": {"je_mi_zle": 0, "zavolat_sestru": 0, "nerozumi": 0},
  "archivovan_at": null
}]}
```

`stav_planu`: `ceka_na_schvaleni` (existuje koncept) · `schvaleno` · `zadny`.
`upozorneni` počítá jen nevyřízená.

### `POST /api/karty`

Tělo je celá JSON karta (formát `sample-patients/*.json`). Nový `karta_id` založí pacienta, existující přidá novou verzi karty (stará zůstává). Pak se plán přepočítá.

```json
{"pacient_id": "…", "karta_id": "FIKT-005", "verze": 2,
 "varovani": ["udalosti[3].typ: unknown value \"revize\""],
 "prepocet": {"vysledek": "novy_koncept", "plan_id": "…", "zmen": 4}}
```

`varovani` nevadí (neznámý `typ`/`stav`). Chyby (`chyby`) nahrání odmítnou celé.

### `GET /api/pacienti/{id}/plany`

Koncept a schválený plán, kterýkoli může být `null`.

```json
{"koncept": {
   "id": "8b81e507-…", "stav": "koncept", "sim_cas": "2026-11-23T16:30:00+01:00",
   "predchozi_id": null, "vytvoreno_at": "…", "schvalil": null, "schvaleno_at": null,
   "vety": [{
     "id": "6509ccfd-…",
     "oblast": "jidlo_piti", "poradi": 1, "stav": "ano",
     "text": "Smíte jíst podle své diety: Racionální (běžná).",
     "text_puvodni": "Smíte jíst podle své diety: Racionální (běžná).",
     "jednodussi": [],
     "zdroje": ["O01"],
     "klic": "jidlo_piti:stav"
   }]},
 "schvaleny": null}
```

- `text` je to, co uvidí pacient (po úpravě sestrou), `text_puvodni` je ze šablony.
- `zdroje` jsou id údajů, ze kterých věta vychází. Detail přes `/zdroje/{zdroj}`.
- `jednodussi` jsou varianty pro „Nerozumím“, od nejméně po nejvíc zjednodušenou. Může být prázdné; pak „Nerozumím“ rovnou nabídne sestru.
- `klic` je stabilní napříč plány (oblast + id údaje).

### `PATCH /api/vety/{id}`

```json
{"text": "Zatím nic nejezte a nepijte.", "kdo": "sestra Jana"}
```

Jen ve větě konceptu (jinak 409). `text_puvodni` a `zdroje` zůstanou. Úprava smaže `jednodussi`, protože varianty vznikly z původního textu.

### `POST /api/plany/{id}/schvalit`

```json
{"schvalil": "sestra Jana"}
```

Koncept → schválený, předchozí schválený → nahrazený. Druhé schválení vrátí 409.

### `GET /api/pacienti/{id}/zdroje/{zdroj}`

Údaj z karty přesně tak, jak je uložený (poslední verze karty), pro „klik na větu → odkud to je“. `O…`, `U…`, `V…`, `P…`, `karta_id` (hlavička pacienta), `S…` (údaj zadaný sestrou). **Nefiltrované, jen pro sestru.**

```json
{"id": "O01", "typ": "lacneni", "nazev": "Nic ústy", "detail": "Nejíst, nepít — ani vodu. Do odvolání.",
 "duvod": "Zatím není jasné, jestli bude potřeba operace.",
 "platnost_od": "2026-11-23T09:45:00+01:00", "platnost_do": "2026-11-23T18:00:00+01:00",
 "znamo_od": "2026-11-23T09:45:00+01:00", "ordinoval": "chirurg, ambulance"}
```

### `POST /api/pacienti/{id}/doplneny`

Živá změna, která v kartě není (posunutá operace, horečka, nová ordinace). Nic se nepřepisuje, dostane id `S01`, `S02`… a plán se přepočítá.

```json
{"druh": "historie", "udalost_id": "U05",
 "data": {"stav": "odlozeno", "duvod": "Na sále je akutní případ."},
 "znamo_od": "2026-11-23T12:30:00+01:00",
 "sdeleni": "lze_sdelit", "zadal": "garant"}
```

| `druh` | `data` ve tvaru | `udalost_id` |
|---|---|---|
| `ordinace` | položka `ordinace` z karty (`typ`, `nazev`, `detail`, `kod`, `platnost_od`…; `platnost_od` chybí → `znamo_od`) | — |
| `udalost` | položka `udalosti` z karty (`typ`, `nazev`, `historie: [{stav, …}]`) | — |
| `historie` | jeden záznam historie (`stav`, `cas_vysetreni`, `duvod`; `cas` chybí → `znamo_od`) | povinné, např. `U07` |

`sdeleni`: `lze_sdelit` · `po_uvolneni_lekarem` (pak `data.uvolneno_od`) · `az_po_osobnim_sdeleni` (pacient neuvidí nikdy).
Údaj se v plánu objeví až v simulovaném čase ≥ `znamo_od`.

```json
{"id": "S01", "prepocet": {"vysledek": "beze_zmeny", "plan_id": "…", "zmen": 0}}
```

### `POST /api/pacienti/{id}/archivovat`, `POST /api/pacienti/{id}/obnovit`

Tělo volitelné: `{"kdo": "sestra Jana"}`. Archivace zruší všechna párování tabletu a nepoužité kódy.

### `POST /api/pacienti/{id}/parovaci-kod`

Tělo volitelné: `{"kdo": "sestra Jana"}`. Vytvoří jednorázový šestimístný kód platný 10 minut. Předchozí nepoužité kódy pacienta tím přestanou platit. U archivovaného pacienta vrací 409.

```json
{"kod": "408677", "plati_do": "2026-11-27T21:33:04.912+01:00"}
```

QR kód poskládá frontend: URL stránky pacienta s kódem, např. `https://…/pacient?kod=408677`. Stránka pacienta ho pak pošle na `POST /api/pacient/parovani`.

### `DELETE /api/pacienti/{id}/parovani?kdo=…`

Odebere tablet: zruší všechny session pacienta a nepoužité kódy. Tablet pak dostává 401.

```json
{"zruseno_session": 1}
```

V seznamu pacientů je `sparovano`: počet tabletů s platnou session.

### Zatím není

- upozornění a reakce pacientů v reálném čase, vyřízení upozornění (#14)

## Simulace (porota, tým)

### `PUT /api/pacienti/{id}/sim-cas`

```json
{"sim_cas": "2026-11-23T12:00:00+01:00", "kdo": "porota"}
```

Uloží simulovaný čas u pacienta (vidí ho všechna zařízení) a přepočítá plán. Čas před `pacient.znamo_od` vrátí 400.

```json
{"sim_cas": "2026-11-23T12:00:00+01:00",
 "prepocet": {"vysledek": "novy_koncept", "plan_id": "…", "zmen": 15}}
```

`prepocet.vysledek`: `novy_koncept` · `beze_zmeny` (stejné jako schválený plán, čekající koncept se zahodí) · `koncept_beze_zmeny` (stejné jako čekající koncept, úpravy sestry zůstávají).

### `GET /api/pacienti/{id}/okamziky`

Všechny okamžiky, kdy se může něco změnit, seřazené. Pro krokování posuvníku.

```json
{"okamziky": ["2026-11-23T13:00:00+01:00", "2026-11-23T13:30:00+01:00", "…"]}
```

### `GET /api/pacienti/{id}/nahled?t=…`

Plán v libovolném čase, nic neukládá (bez `t` v simulovaném čase pacienta). Stejný tvar jako plán, bez `id` vět.

### `POST /api/pacienti/{id}/prepocitat`

Ruční přepočet (normálně není potřeba).

### `GET /api/pacienti/{id}/stav?t=…`

Co aplikace smí v čase T vědět, po filtru citlivých údajů. Vstup šablon, ladění. Pacientovi se neukazuje.

## Pacient (tablet u lůžka)

Všechno pod `/api/pacient` kromě párování vyžaduje cookie `hjb_session` z párování. Bez platné session (nespárováno, sestra párování zrušila, pacient archivován) vrací **401** `{"error": "not paired"}` a žádná data. Frontend pak ukáže jen „Naskenujte QR kód nebo zadejte kód od sestry“.

Cookie je `HttpOnly; Secure; SameSite=Lax`, takže ji JavaScript nevidí a prohlížeč ji posílá sám. Na `http://localhost` funguje i se `Secure`. Frontend musí běžet na stejné doméně jako API (přes proxy), jinak ji prohlížeč nepošle.

### `POST /api/pacient/parovani`

```json
{"kod": "408677"}
```

Platný kód nastaví cookie a vrátí totéž co `GET /api/pacient`. Neplatný, prošlý nebo už použitý kód vrátí 400. Po 10 špatných kódech za minutu z jedné adresy (100 celkem) vrací 429.

### `GET /api/pacient`

```json
{"jmeno": "Petr Dvořák", "pokoj": "9", "sim_cas": "2026-11-23T13:00:00+01:00"}
```

### `GET /api/pacient/plan`

Poslední schválený plán. Stejnou odpověď dostane sestra pro náhled na `GET /api/pacienti/{id}/plan-pacienta`.

```json
{"meni_se": true,
 "upozorneni": "Váš plán se mění, zeptejte se sestry.",
 "schvaleno_at": "2026-11-27T20:41:03.512+01:00",
 "vety": [
   {"oblast": "jidlo_piti", "stav": "zeptat_se", "text": "Zeptejte se sestry, co teď smíte jíst a pít.", "jednodussi": []},
   {"id": "…", "oblast": "leky", "stav": "ano", "text": "Nový lék Metamizol …", "jednodussi": ["…"]}
 ]}
```

- `meni_se: true` = čeká nový koncept; všechny věty o jídle a pití jsou nahrazené „zeptejte se sestry“.
- Bez schváleného plánu: `upozorneni: "Plán dne pro Vás zatím připravujeme. Zeptejte se sestry."` a jen věta o jídle.
- Věty s `oblast: "zmena"` jsou „co se změnilo“ od minulého schváleného plánu, nemají `stav`.

### Zatím není

- reakce Rozumím / Nerozumím, Je mi zle, Zavolat sestru (#14, #16)
- SSE se změnami plánu (#22)

## Hodnoty

| Pole | Hodnoty |
|---|---|
| `oblast` | `jidlo_piti`, `dieta`, `mobilita`, `operace`, `priprava`, `konzilia`, `odbery`, `ct_uzv`, `leky`, `vysledky`, `zmena` (v tomto pořadí; `zmena` jsou v plánu první) |
| `stav` věty | `ano`, `ne`, `nevime` (ještě se neví), `zeptat_se` (zeptejte se sestry); u `zmena` chybí |
| `jidlo_piti:stav` | souhrnná věta o jídle, je v plánu vždy |
| `stav` plánu | `koncept`, `schvaleny`, `nahrazeny` |
