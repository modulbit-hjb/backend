# API backendu

Jak tablet napojit krok za krokem (proxy, párování, kód): [FRONTEND.md](FRONTEND.md). Tady je referenční popis endpointů.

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
  "archivovan_at": null,
  "dite": {"je": false, "vek": 67, "rucne": null, "profil": []}
}]}
```

`dite` viz [Dětský režim](#dětský-režim).

`stav_planu`: `ceka_na_schvaleni` (existuje koncept) · `schvaleno` · `zadny`.
`upozorneni` počítá jen nevyřízená.

### `POST /api/karty`

Tělo je celá JSON karta (formát `sample-patients/*.json`), nebo FHIR R4 `Bundle` (pozná se podle `Content-Type: application/fhir+json` nebo podle pole `resourceType`; viz [FHIR](#fhir)). Bundle se nejdřív převede na kartu a uloží se ta karta, ne Bundle. Nový `karta_id` založí pacienta, existující přidá novou verzi karty (stará zůstává). Pak se plán přepočítá.

```json
{"pacient_id": "…", "karta_id": "FIKT-005", "verze": 2,
 "varovani": ["udalosti[3].typ: unknown value \"revize\""],
 "prepocet": {"vysledek": "novy_koncept", "plan_id": "…", "zmen": 4}}
```

`varovani` nevadí (neznámý `typ`/`stav`, u FHIR i doplněné výchozí hodnoty, začínají `fhir:`). Chyby (`chyby`) nahrání odmítnou celé.

Když nová verze karty nemá událost, ke které sestra dřív zadala změnu (`doplneny` s `druh: historie`, třeba `U08` u FIKT-005 verze 2), nahrání projde a ta změna se přestane používat. Zůstane uložená a ve `varovani` je věta `doplněný údaj S01 (změna u události U08) se už nepoužije: …`. Novou změnu k události, kterou současná karta nemá, backend dál odmítne.

### Ručně psané listy (OCR)

Jen když běží backend s `OPENROUTER_API_KEY`, jinak `503`. Sestra vyfotí ručně psané ordinace a dekurz, backend je přečte vision modelem (`RUKOPIS_MODEL`, výchozí `anthropic/claude-haiku-5.5`) a složí z nich **návrh karty**. Nic se neukládá: sestra návrh zkontroluje, opraví a nahraje přes [`POST /api/karty`](#post-apikarty). Úlohy žijí jen v paměti backendu 2 hodiny.

#### `POST /api/rukopis`

`multipart/form-data`, pole `foto` = jeden soubor na list (1–12, JPEG nebo PNG, každý do 25 MB). Pořadí nevadí, listy se seřadí podle „List č.“. Velké fotky z mobilu backend sám otočí podle EXIF a zmenší. HEIC z iPhonu neprojde (`400`); prohlížeč ho převede, když fotku před odesláním vykreslí do `<canvas>` a pošle jako JPEG.

```json
202 {"id": "9f2c…", "stav": "cte", "listu": 6, "precteno": 0, "cena_usd": 0, "vytvoreno": "…"}
```

Čtení trvá zhruba 30–60 s. Průběh chodí jako SSE `rukopis` na [`/api/udalosti`](#get-apiudalosti-sse), výsledek je v `GET /api/rukopis/{id}`.

#### `GET /api/rukopis/{id}`

```json
{"id": "9f2c…", "stav": "hotovo", "listu": 6, "precteno": 6, "cena_usd": 0.024,
 "karta": {"verze_formatu": "0.1", "pacient": {…}, "ordinace": […], "udalosti": […], "prevod": {…}},
 "chyby": null, "varovani": ["ordinace[15].kod: …"]}
```

`stav`: `cte` (čte fotky, `precteno` z `listu`) → `prevadi` (skládá kartu) → `hotovo`, nebo `chyba` (`chyba` = text). `chyby` = návrh zatím neprojde validací karty (třeba nečitelná hlavička); sestra to opraví před nahráním. `varovani` jako u `POST /api/karty`.

`karta` je běžná karta plus objekt `prevod`. Backend neznámá pole ignoruje a kartu ukládá tak, jak přišla, takže `prevod` zůstane i v [`GET /api/pacienti/{id}/karta`](#get-apipacientiidkarta):

| Pole | Co v něm je | K čemu v UI |
|---|---|---|
| `ke_kontrole` | `[{id, radek, proc}]`: položka karty (`O05`, `U03`), řádek listu a proč | zvýraznit položku, ukázat důvod |
| `nejiste` | `[{id, radek, slova}]`: slova, která OCR nepřečetlo spolehlivě | podtrhnout slova v textu položky |
| `puvod` | `{"O05": ["L1R5"], "U03": ["L3R2", "L3R4"]}`: ze kterých řádků položka vznikla | „odkud to je“ |
| `radky` | `{"L1R5": {list, druh, foto, foto_index, cas, napsano}}`: řádek, jak je na papíře | ukázat originál vedle návrhu |

Řádek `L3R2` = 3. list (podle pořadí), 2. řádek. Každý řádek z papíru je v kartě právě jednou, s časem, který je na papíře. Výjimkou jsou celé přeškrtnuté řádky: ty v kartě nejsou a jsou v `ke_kontrole`. Výsledky laboratoří a pomůcky na listech nejsou, `vysledky` a `pomucky` zůstávají prázdné.

#### `GET /api/rukopis/{id}/foto/{n}`

`n`-tá nahraná fotka (`foto_index`, od 1), jak šla do modelu. Pro porovnání návrhu s papírem.

### Pacienti z IRIS (NIS)

Jen když běží backend s `IRIS_FHIR_URL` (FHIR R4 server InterSystems IRIS, viz [FHIR](#fhir)); jinak `503`. Když IRIS neodpovídá nebo vrátí chybu, `502` s textem od IRIS.

#### `GET /api/iris/pacienti?q=`

Bez `q` pacienti, kteří teď leží v nemocnici (`Encounter` ve stavu `in-progress`). S `q` hledání podle jména nebo identifikátoru, i mezi nehospitalizovanými (`hospitalizace: null`). Hospitalizovaní jsou první, pak podle jména.

```json
{"pacienti": [{
  "fhir_id": "FIKT-001", "karta_id": "FIKT-001", "jmeno": "Jan Novák", "pohlavi": "muž", "rocnik": 1959,
  "hospitalizace": {"encounter_id": "FIKT-001-hospitalizace", "oddeleni": "Chirurgie B, pokoj 12",
                    "pokoj": "12", "od": "2026-11-23T10:50:00+01:00"},
  "v_aplikaci": {"pacient_id": "…", "verze_karty": 2, "archivovany": false}
}]}
```

- `fhir_id` je id v IRIS (jde do importu), `karta_id` je id karty, které import dostane. U našich pacientů jsou stejné, u cizích (Synthea) ne.
- `v_aplikaci` = pacient se stejnou kartou už tu je (aktivní má přednost před archivovaným), jinak `null`. Import pak přidá novou verzi karty.
- `rocnik`, `pohlavi`, `hospitalizace.oddeleni`, `pokoj`, `od` můžou chybět.

#### `POST /api/iris/pacienti/{fhir_id}/import`

Načte pacienta z IRIS (`Patient/{id}/$everything` + jeho `Task`) a uloží ho jako nahraný FHIR Bundle. Odpověď `201` je stejná jako u [`POST /api/karty`](#post-apikarty), včetně `varovani` `fhir: …`. `404` = v IRIS není, `422` = z dat v IRIS nejde složit karta (`chyby`), nic se neuložilo.

#### `POST /api/pacienti/{id}/iris/aktualizovat`

Znovu načte kartu pacienta z IRIS (dohledá ho podle `karta_id`). Když se nic nezměnilo, nová verze nevznikne:

```json
{"pacient_id": "…", "karta_id": "FIKT-005", "verze": 1, "varovani": null, "zmena": false}
```

Jinak `201` jako u `POST /api/karty` (nová verze, přepočet plánu). Za změnu se nepočítají poznámky organizátorů (`jak_cist`, `upozorneni`), které FHIR nenese. `404` = pacient tu není, nebo ho IRIS nezná.

#### Zápis zpátky do IRIS

Backend po každé změně pošle do IRIS na pozadí aktuální stav pacienta: po nahrání nebo importu karty, doplněném údaji, schválení plánu, úpravě věty, upozornění z tabletu (i vyřízení a odvolání) a reakci na větu. Nemocnice tak v NIS vidí, co pacient dostal. Jde o jednu transakci (všechno, nebo nic):

- **pacient, kterého do IRIS zapsala tahle aplikace** (jeho `Patient` má štítek `planno`) nebo kterého IRIS ještě nezná: celá karta i s doplněnými údaji (`S01…`), schválený plán jako `CarePlan` a `Provenance`. Položky, které nová verze karty vynechala, se smažou (`DELETE`).
- **pacient z jiného systému:** jen to, co vzniklo v aplikaci (`CarePlan`, `Communication`, `Provenance`). Jeho data se nepřepisují, protože karta nezná všechny jejich prvky.
- **upozornění z tabletu** (u obou): `Communication` od pacienta pro sestru. `je_mi_zle` má prioritu `urgent`, `zavolat_sestru` `asap`, `nerozumi` `routine` s citovanou větou a odkazem na `CarePlan`. Stav je `in-progress`, po vyřízení `completed` (kdo vyřídil je v `note`), po odvolání pacientem `stopped`.
- Mažou se jen zdroje se štítkem `planno`, starší `Provenance` zůstávají jako historie. Co v IRIS už je beze změny, se neposílá znovu, takže v `_history` jsou jen skutečné změny.

Když IRIS neběží, zápis se neopakuje. Stav se dorovná při další změně nebo přes `odeslat`.

#### `POST /api/pacienti/{id}/iris/odeslat`

Tělo nepovinné: `{"kdo": "Jana Nováková"}` (jde do `Provenance`). Zapíše hned a vrátí, co poslal:

```json
{"odeslano": true, "zapsano": ["CarePlan/FIKT-001-plan"], "smazano": [], "beze_zmeny": 86, "cas": "…"}
```

`odeslano: false` = IRIS už měl všechno. `502` = IRIS zápis odmítl nebo neodpovídá.

#### `GET /api/pacienti/{id}/iris`

Poslední zápis (i ten na pozadí): `{"fhir_id": "FIKT-001", "souhrn": {…jako u odeslat}, "chyba": "…", "cas": "…", "probiha": 0}`, nebo `{"souhrn": null, "probiha": 0}`, když od startu backendu žádný nebyl. `probiha` = kolik zápisů na pozadí ještě běží (> 0 → „čeká na odeslání“). Drží se jen v paměti.

### Dětský režim

Pacient je dítě, když `pacient.vek` z karty je pod 18 let, nebo když to sestra přepne ručně. Pro dítě backend přes OpenRouter (stejný `OPENROUTER_API_KEY` jako rukopis, model `PARAFRAZE_MODEL`, výchozí `anthropic/claude-haiku-5.5`) přepíše každou větu konceptu do dětské řeči podle profilu (`internal/parafraze`). Sestra dětské texty schvaluje spolu s plánem.

```json
"dite": {"je": true, "vek": 8, "rucne": null, "profil": ["strach_krev", "autismus"]}
```

- `je`: dětský režim platí. `vek`: z poslední verze karty (`null`, když chybí). `rucne`: `true`/`false` = sestra přepnula, `null` = podle věku.
- `profil`: `strach_krev` (bojí se krve a jehel: žádná slova krev, jehla, píchnutí…), `citlivy` (citlivé, úzkostné: klidně, bez strašidelných slov, nic nezamlčet), `autismus` (PAS: doslovně, krok za krokem, bez metafor, „možná“ jen když to věta říká). Věkové pásmo (do 6, 7–12, 13–17 let) mění délku vět a slova.
- AI dostane jen hotové věty plánu (oblast, stav, text), nikdy kartu, takže se k ní nedostane nic, co plán neukazuje (`az_po_osobnim_sdeleni`, neznámý čas).
- Každý výstup backend zkontroluje (`parafraze.Zkontroluj`): žádné číslo, čas, číslovka ani jednotka, která není v původní větě; žádný slib „nebude to bolet“; nejistota („nevíme“, „nerozhodlo se“) a „zeptej se sestry“ zůstanou; u jídla a pití se stavem `ne`/`nevime` text jasně řekne „nejez / nepij / nalačno“ a mimo `ano` nikdy „smíš jíst“; u `strach_krev` žádné zakázané slovo. Věta, která neprojde (nebo AI selže, nebo klíč chybí), dostane `detsky_stav: "puvodni"` a dítě uvidí původní schválený text.
- Výsledky, které prošly, jsou v mezipaměti `parafraze` (věta + oblast + stav + profil), takže přepočet plánu se stejnými větami AI nevolá.

#### `PUT /api/pacienti/{id}/dite`

```json
{"rucne": true, "profil": ["strach_krev"], "kdo": "sestra Jana"}
```

`rucne: null` = podle věku. Neznámý příznak → 400. Odpověď `{"dite": {…}, "plan_id": "…" | null}`. Když je pacient dítě, dětské texty konceptu se smažou a připraví znovu; když koncept není, vznikne kopie schváleného plánu jako nový koncept (dětské texty pro nový profil musí sestra schválit). Na tablet jde událost `plan` (přepne vzhled), sestře `pacient` a `plan`. Až jsou dětské texty hotové, sestře přijde `plan` s `vysledek: "detske_texty"`.

### `GET /api/pacienti/{id}/plany`

Koncept a schválený plán, kterýkoli může být `null`. Navíc `dite` (viz [Dětský režim](#dětský-režim)) a `ai: true|false` (jestli je AI pro dětské texty zapnutá).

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
     "klic": "jidlo_piti:stav",
     "cas": null, "od": null, "do": null,
     "nazev": null, "duvod": null, "lek": null,
     "reakce": null, "nerozumim": 0, "vzato": null, "kdy": null,
     "text_detsky": "Teď můžeš jíst normální jídlo.", "jednodussi_detske": ["Můžeš jíst."], "detsky_stav": "ok"
   }]},
 "schvaleny": null,
 "dite": {"je": true, "vek": 8, "rucne": null, "profil": []},
 "ai": true}
```

- `text_detsky`, `jednodussi_detske`, `detsky_stav`: dětská parafráze. `detsky_stav`: `null` = připravuje se (u dospělého zůstává `null` a nic se nedělá), `ok` = AI, prošlo kontrolou, `puvodni` = dítě uvidí `text` (`text_detsky` je `null`), `upraveno` = napsala sestra. Dokud je u dítěte některá věta `null`, frontend schválení nepustí (připraví se do 2 minut, jinak `puvodni`).

- `text` je to, co uvidí pacient (po úpravě sestrou), `text_puvodni` je ze šablony.
- `zdroje` jsou id údajů, ze kterých věta vychází. Detail přes `/zdroje/{zdroj}`.
- `jednodussi` jsou varianty pro „Nerozumím“, od nejméně po nejvíc zjednodušenou, nejvýš 3. Počet úrovní je délka pole. Může být prázdné (např. závěr lékaře nebo „EKG: hotovo.“, které jednodušeji říct nejde); pak „Nerozumím“ rovnou nabídne sestru.
  - Varianty mají stejné `zdroje` jako věta. Neuvádějí žádný čas, který není ve větě, a texty z karty (detail, dávkování, důvod stavu) nechávají doslova.
  - Souhrn jídla a pití (`jidlo_piti:stav`) má vždy aspoň 2 varianty a u `ne`/`nevime` žádná neřekne „smíte jíst“.
- `klic` je stabilní napříč plány (oblast + id údaje).
- `cas` je, kdy událost proběhne: jen potvrzený čas a jen dokud je událost před sebou (naplánováno, objednáno, připravuje se). `od` je, odkdy platí ordinace, která ještě nezačala (lačnění od půlnoci, nový lék od 21:00). Obojí je RFC 3339, jinak `null`.
- `do` je, dokdy ordinace platí (`platnost_do` z karty, jen když je v budoucnu). Text ho uvádí, a když ho šablona sama neobsahuje, přidá na konec „Platí do 22:00.“ / „Platí do půlnoci (do 0:00).“ / „Platí v úterý 24. 11. do 6:00.“ **U lačnění a u diety bez známého kódu `do` není:** konec lačnění v kartě často stojí vedle „do odvolání“ a nesmí se číst jako „potom smíte jíst“. Co platí potom, řekne nový plán.
  - Text věty vždycky uvádí stejný čas. Když ho sestra z textu úpravou smaže, `cas`/`od`/`do` se vynuluje.
- Pole z karty, doslova a **jen když je text věty obsahuje** (sestra je tedy vidí ve schvalovaném textu). Jinak `null`.
  - `nazev`: název ordinace, události nebo výsledku („Plánovaná operace tříselné kýly“, „Zolpidem 10 mg“, „Racionální“). Hodí se jako nadpis, třeba pro „Další vás čeká“. U souhrnu jídla a pití a u sdělení lékaře není.
  - `duvod`: důvod z karty (lačnění, sledování, zrušená nebo odložená událost), v textu jako „Důvod: …“.
  - `lek`: jen u léku (`typ: lek`, ne infuze), `{cesta, davkovani, ucel, duvod_stavu, novy}`. Každé textové pole jen když ho text obsahuje (u pozastaveného léku tedy chybí `davkovani`). `novy: true` = text říká „Nový lék“.
  - Úprava věty sestrou pole, která nový text už neobsahuje, vynuluje (`lek` zůstane jako objekt, aby šlo poznat, že jde o lék).
- `reakce` je poslední reakce pacienta (`rozumim` zeleně / `nerozumim` oranžově / `null`), `nerozumim` je kolikrát řekl „Nerozumím“.
- `kdy` je, kdy se to, o čem věta mluví, děje nebo stalo, podle záznamů karty známých v čase plánu: začátek ordinace, potvrzený čas události (jinak čas jejího posledního stavu), kdy byl výsledek pacientovi uvolněn, kdy byla pomůcka zavedena nebo odstraněna. RFC 3339, `null` u vět bez takového záznamu (např. „Zeptejte se sestry“). Je i v `GET /api/pacient/plan`.
- `vzato` je jen u léku, který jde teď odškrtnout (viz `PUT /api/vety/{id}/vzato`): `true` = sestra zaznamenala, že si ho pacient v aktuální simulovaný den vzal, `false` = zatím ne. U ostatních vět `null`.

### `PATCH /api/vety/{id}`

```json
{"text": "Zatím nic nejezte a nepijte.", "kdo": "sestra Jana"}
```

Jen ve větě konceptu (jinak 409). `text_puvodni` a `zdroje` zůstanou. Úprava smaže `jednodussi`, protože varianty vznikly z původního textu, a vynuluje `cas`/`od`/`do` a pole z karty (`nazev`, `duvod`, `lek.*`), které nový text už neuvádí. Dětský text se z upraveného textu připraví znovu.

```json
{"text_detsky": "Zatím nic nejez a nepij.", "kdo": "sestra Jana"}
```

S `text_detsky` se mění jen dětský text (`detsky_stav: "upraveno"`), `""` = dítě uvidí původní `text` (`puvodni`).

### `PUT /api/vety/{id}/vzato`

```json
{"vzato": true, "kdo": "sestra"}
```

Sestra odškrtne, že si pacient lék vzal („Vzato“), `false` odškrtnutí zruší. **Odškrtává jen sestra**, tablet pacienta stav jen ukazuje (cesta pro pacienta neexistuje). Opakované nastavení stejné hodnoty nic nemění. Platí pro **aktuální simulovaný den pacienta** (podle `sim_cas`, Europe/Prague): další den je lék zase neodškrtnutý. `kdo` jde do auditu (výchozí `sestra`).

```json
{"pacient_id": "…", "veta_id": "aa55b269-…", "ordinace_id": "O09", "vzato": true, "den": "2026-11-23"}
```

- Jde jen u vět, které mají v plánu `vzato` různé od `null`: lék (`oblast` `leky` nebo premedikace v `priprava`) se `stav: "ano"`, který už platí. Infuze ne, pozastavený lék ne.
- Odškrtnutí patří k ordinaci (`ordinace_id`), ne k větě, takže přežije nový plán i novou verzi karty.
- Po změně jde událost `vzato` sestře i na tablet pacienta (tablet si znovu načte plán).
- 400 = věta není lék k odškrtnutí, 409 = lék začíná později (`od` je v budoucnu) nebo věta není z aktuálně schváleného plánu (načíst plán znovu), 404 = věta neexistuje.

### `POST /api/plany/{id}/schvalit`

```json
{"schvalil": "sestra Jana"}
```

Koncept → schválený, předchozí schválený → nahrazený. Druhé schválení vrátí 409.

### `GET /api/pacienti/{id}/karta`

Poslední verze karty pacienta přesně tak, jak byla nahraná, pro formulář „Upravit pacienta“. Úprava se posílá zpátky přes `POST /api/karty` (stejný `karta_id` = nová verze, stará zůstává).

```json
{"verze": 2, "karta": {"verze_formatu": "0.1", "pacient": {"id": "FIKT-002", "jmeno": "Petr Dvořák", …}, "ordinace": […], …}}
```

### `GET /api/pacienti/{id}/fhir`

Poslední verze karty jako FHIR R4 `Bundle` (`type: collection`, `Content-Type: application/fhir+json`). Údaje doplněné sestrou (`S01…`) nejsou součástí karty, takže tu nejsou. Bundle jde poslat zpátky přes `POST /api/karty`, vznikne tatáž karta.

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

Tělo volitelné: `{"kdo": "sestra Jana"}`. Archivace zruší všechna párování tabletu a nepoužité kódy. Obnovení vrátí pacienta do seznamu se všemi verzemi karty, jak byly; když mezitím vznikl aktivní pacient se stejným `karta_id` (karta nahraná znovu), vrátí 409.

Karta archivovaného pacienta nahraná znovu přes `POST /api/karty` založí nového pacienta (verze 1), archivovaný zůstane v archivu.

### `POST /api/pacienti/{id}/parovaci-kod`

Tělo volitelné: `{"kdo": "sestra Jana"}`. Vytvoří jednorázový šestimístný kód platný 30 minut. Předchozí nepoužité kódy pacienta tím přestanou platit. U archivovaného pacienta vrací 409.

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

### `GET /api/upozorneni`

Otevřená upozornění od pacientů. „Je mi zle“ je první, pak od nejstaršího. `?vse=1` přidá upozornění vyřízená za poslední den.

```json
{"upozorneni": [{
  "id": "da1f15ac-…", "pacient_id": "…", "jmeno": "Lucie Marková", "pokoj": "7",
  "typ": "nerozumi",
  "veta_id": "…", "veta_text": "Zeptejte se sestry, jestli smíte jíst a pít.",
  "vytvoreno_at": "…", "prijato_at": null, "vyrizeno_at": null, "vyridil": null
}]}
```

`typ`: `je_mi_zle` · `zavolat_sestru` · `nerozumi` (pacient nerozumí větě `veta_id`; když pak dá „Rozumím“, upozornění se samo uzavře).

Upozornění, které pacient sám odvolal („byl to omyl“), má `vyridil: "pacient: odvoláno"` a v `?vse=1` zůstává vidět.

`prijato_at`: sestra klikla „Jdu tam“ (`POST …/prijmout`). Upozornění je dál otevřené, dokud ho sestra nevyřídí. Když pacient zmáčkne totéž znovu, `prijato_at` se smaže a sestře přijde nové `upozorneni` (poplach znovu).

### `POST /api/upozorneni/{id}/prijmout`

```json
{"kdo": "sestra Jana"}
```

Sestra jde za pacientem: poplach se zavře, tablet ukáže „Sestra už jde“, upozornění zůstává otevřené do `vyridit`. Opakované přijetí nevadí, u vyřízeného vrátí 409.

### `POST /api/upozorneni/{id}/vyridit`

```json
{"vyridil": "sestra Jana"}
```

Druhé vyřízení vrátí 409.

### `GET /api/udalosti` (SSE)

Proud změn pro sesternu, `EventSource("/api/udalosti")`. Události říkají jen co se změnilo, data si frontend stáhne znovu.

| `event` | `data` | Co znovu načíst |
|---|---|---|
| `pripojeno` | — | všechno (první událost po každém připojení, i po výpadku) |
| `upozorneni` | `{upozorneni: {…jako v GET /api/upozorneni}}` | ukázat popup, seznam upozornění |
| `upozorneni_prijato` | `{upozorneni_id, pacient_id, kdo}` | zavřít popup, seznam upozornění |
| `upozorneni_vyrizeno` | `{upozorneni_id, pacient_id, vyridil}`, po odvolání pacientem navíc `odvolano: true` | zavřít popup, seznam upozornění |
| `reakce` | `{pacient_id, veta_id, typ, pokus}` | barvy vět pacienta |
| `vzato` | `{pacient_id, veta_id, ordinace_id, vzato, den}` | odškrtnuté léky pacienta (jen když se hodnota změnila; odškrtla je sestra) |
| `plan` | `{pacient_id, vysledek, plan_id}` (`vysledek`: `novy_koncept`, `beze_zmeny`, `koncept_beze_zmeny`, `schvaleno`, `uprava_vety`) | plány pacienta, seznam |
| `pacient` | `{pacient_id, …}` (nahrání karty, archivace, spárování) | seznam pacientů |
| `iris` | `{pacient_id, odeslano, chyba?}` (zápis do IRIS doběhl) | `GET /api/pacienti/{id}/iris` |
| `rukopis` | `{id, stav, precteno, listu}` (čtení ručně psaných listů postoupilo) | `GET /api/rukopis/{id}`, když `stav` je `hotovo` nebo `chyba` |

Každých 25 s chodí komentář `: ping`, takže spojení přes Cloudflare Tunnel nespadne.

### `GET /api/audit`

Auditní stopa: kdo co kdy změnil, od nejnovějšího. Podklad pro dashboard a pro historii v detailu pacienta.

| Parametr | |
|---|---|
| `pacient` | jen tento pacient (UUID), neznámý → 404 |
| `akce` | jen tyto akce, čárkou: `?akce=schvaleni,uprava_vety` |
| `limit` | kolik záznamů, výchozí 50, nejvýš 500 |
| `pred` | další stránka: hodnota `dalsi` z předchozí odpovědi |

```json
{"zaznamy": [{
  "id": 13,
  "pacient_id": "25406044-…", "karta_id": "FIKT-004", "jmeno": "Marie Svobodová",
  "kdo": "MUDr. Král",
  "akce": "schvaleni",
  "data": {"plan": "f0d1b437-…"},
  "cas": "2026-11-28T00:37:00.6+01:00"
}], "dalsi": 8}
```

`dalsi: null` = žádné starší záznamy. `kdo` je jméno zadané ve formuláři, `"pacient"` u akcí z tabletu, `null` když ho nikdo nevyplnil. `cas` je skutečný čas zápisu, ne simulovaný.

| `akce` | `data` |
|---|---|
| `nahrani_karty` | `{verze}` |
| `zmena_casu` | `{sim_cas}` |
| `novy_udaj` | `{id, druh}` (`S01`…) |
| `novy_koncept` | `{plan, zmen, sim_cas}` |
| `uprava_vety` | `{veta, pred, po}` (text před a po úpravě) |
| `schvaleni` | `{plan}` |
| `archivace`, `obnoveni` | `{}` |
| `parovaci_kod` | `{plati_do}` (kód samotný se neukládá) |
| `sparovani` | `{}` |
| `zruseni_parovani` | `{session}` (kolik tabletů se odpojilo) |
| `nove_upozorneni` | `{upozorneni, typ}` („je mi zle“, „zavolat sestru“; opakované stisknutí nový záznam nedělá) |
| `vyrizeni_upozorneni`, `odvolani_upozorneni` | `{upozorneni}`, u odvolání i `typ` |
| `vzato_lek`, `vzato_lek_zruseno` | `{ordinace, den, sim_cas}` |

Reakce Rozumím / Nerozumím se do auditu nepíšou, jsou v `GET /api/pacienti/{id}/plany` u vět.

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

**Přístupový klíč (passkey) po spárování** (frontend #46): když má backend nastavené `PASSKEY_RP_ID`, spárování je hotové až po registraci passkey, nebo (když tablet klíč neumí) po nastavení PINu. Do té doby vrací všechno pod `/api/pacient` kromě `GET /api/pacient`, `POST /api/pacient/passkey/volby`, `POST /api/pacient/passkey` a `POST /api/pacient/pin` **403** `{"error": "passkey required"}` a žádná data. Platí to i pro tablety spárované před zapnutím. Bez `PASSKEY_RP_ID` se nic nevyžaduje, pole `passkey` a `pin` v odpovědích chybí a ty tři endpointy vrací 503.

| Proměnná | Význam |
| --- | --- |
| `PASSKEY_RP_ID` | doména, na které tablet běží (`planno.example.cz` za tunelem, `localhost` při vývoji). Passkey funguje jen na HTTPS nebo `localhost`, ne přes IP adresu. |
| `PASSKEY_ORIGINS` | povolené originy oddělené čárkou; prázdné = `https://<PASSKEY_RP_ID>`. Pro `npm run dev`: `http://localhost:5173`. |

### `POST /api/pacient/parovani`

```json
{"kod": "408677"}
```

Platný kód nastaví cookie a vrátí totéž co `GET /api/pacient` (s passkey tedy `"passkey": false, "pin": false`). Neplatný, prošlý nebo už použitý kód vrátí 400. Po 10 špatných kódech za minutu z jedné adresy (100 celkem) vrací 429.

### `GET /api/pacient`

```json
{"karta_id": "FIKT-004", "jmeno": "Marie Svobodová", "pokoj": "4", "sim_cas": "2026-11-23T13:00:00+01:00",
 "vychozi_nastaveni": {"pismo": "xlarge", "kontrast": true, "hlas": 0.85, "duvody": ["zrak", "sluch"]}}
```

S passkey navíc `"passkey": true|false` (tablet má registrovaný klíč) a `"pin": true|false` (má nastavený PIN). Když jsou obě `false`, tablet ukáže vytvoření klíče a plán nenačítá. Tenhle endpoint odpovídá i bez klíče.

`dite` = pacient je dítě (viz [Dětský režim](#dětský-režim)), tablet ukáže dětský vzhled s maskotem; u dospělého `null`.

`otazky` = funguje „Zeptejte se“ (`POST /api/pacient/otazka`), tedy backend má nastavené IRIS (`IRIS_FHIR_URL`). Při `false` tablet sekci nezobrazí.

`vychozi_nastaveni` = jak má tablet vypadat, dokud si pacient nastavení nezmění sám (#43 ve frontendu). Počítá se jen z karty v `sim_cas` (`internal/karta/nastaveni.go`), nic se nedomýšlí; `null`, když karta nedává důvod nic měnit. Chybějící pole = neměnit.

| Důvod | Kdy | Nastaví |
| --- | --- | --- |
| `zrak` | `pacient.komunikace` zmiňuje větší/velké písmo nebo špatný zrak („špatně vidí“, „slabozraký“). Samotné brýle ne. | `pismo: "xlarge"`, `kontrast: true` |
| `sluch` | `komunikace` zmiňuje nedoslýchavost, naslouchadlo, „špatně slyší“ | `hlas: 0.85` (rychlost čtení, 1 = normální) |
| `vek` | věk ≥ 70 a karta nic neříká o zraku | `pismo: "large"` |

### `POST /api/pacient/passkey/volby`

Bez těla. Vrátí volby pro `navigator.credentials.create()` ve tvaru `PublicKeyCredentialCreationOptionsJSON` (binární hodnoty v base64url, knihovna `go-webauthn/webauthn`):

```json
{"publicKey": {"challenge": "…", "rp": {"name": "planno", "id": "planno.example.cz"},
  "user": {"id": "…", "name": "planno – tablet pacienta", "displayName": "planno – tablet pacienta"},
  "pubKeyCredParams": [{"type": "public-key", "alg": -7}, …], "timeout": 120000,
  "authenticatorSelection": {"authenticatorAttachment": "platform", "residentKey": "preferred", "userVerification": "required"},
  "attestation": "none", "hints": ["client-device"]}}
```

`excludeCredentials` (klíče už registrované z tohoto tabletu) chybí, když žádné nejsou. Klíč patří zámku obrazovky tabletu (obličej, otisk, kód zařízení). `user.id` je UUID pacienta a jméno klíče neobsahuje jméno pacienta, protože tablet se sdílí. Challenge platí 2 minuty a jen na jeden pokus. Nové volání předchozí nedokončenou registraci zruší.

### `POST /api/pacient/passkey`

Tělo = `PublicKeyCredential.toJSON()` vytvořeného klíče (`id`, `rawId`, `type`, `response.clientDataJSON`, `response.attestationObject`, `response.transports`). Backend ověří challenge, origin, RP ID a podpis a uloží veřejný klíč → `{"passkey": true}`. Neověřený klíč nebo chybějící volby → 400 `verification failed` (důvod je v logu backendu). Po chybě je potřeba nejdřív znovu `…/passkey/volby`.

### `POST /api/pacient/pin`

```json
{"pin": "2486"}
```

PIN místo klíče, když ho tablet vytvořit neumí. Přesně 4 číslice, a ne snadno uhodnutelné (0000, 1111…, 1234, 9876…, stejné pravidlo jako `snadnyPin` ve frontendu) → `{"pin": true}`, jinak 400. Ukládá se jen hash (argon2id se solí), nikdy samotný PIN. Nastavuje se jednou: druhý pokus vrátí 409. Zadává se pak při odemykání tabletu (`POST /api/pacient/odemknout/pin`).

### Odemknutí tabletu

Tablet s klíčem nebo PINem se při každém otevření appky (i po obnovení stránky) a po minutě na pozadí sám zamkne (frontend `src/zamek.js`). Odemkne ho klíč nebo PIN z párování, které ověří tyhle endpointy. Je to zámek obrazovky u lůžka, ne přihlášení: cookie platí dál a ostatní endpointy na odemknutí nečekají. Všechny tři chtějí dokončené spárování (jinak 403 `passkey required`) a bez `PASSKEY_RP_ID` vrací 503.

#### `POST /api/pacient/odemknout/volby`

Bez těla → `{"publicKey": {...}}` pro `navigator.credentials.get()` (binární hodnoty base64url: `challenge`, `allowCredentials[].id`). `userVerification` je `required`. Tablet bez klíče (jen PIN) → 409. Volby platí 2 minuty a na jeden pokus; nové volby nahradí starší i rozběhnutou registraci klíče.

#### `POST /api/pacient/odemknout/klic`

Tělo = `PublicKeyCredential.toJSON()` podpisu (`id`, `rawId`, `type`, `response.clientDataJSON`, `response.authenticatorData`, `response.signature`, `response.userHandle`). Backend ověří challenge, origin, RP ID, příznak ověření uživatele a podpis klíčem z párování → `{"odemceno": true}`. Jinak 400 `verification failed` (důvod v logu) a je potřeba nejdřív znovu `…/odemknout/volby`.

#### `POST /api/pacient/odemknout/pin`

```json
{"pin": "2486"}
```

Správný PIN → `{"odemceno": true}`. Špatný → 400 `{"error": "wrong pin", "zbyva": 3}` (kolik pokusů zbývá). Po **5 špatných PINech za sebou** backend tablet odpáruje (zapíše `zruseni_parovani` s `"duvod": "spatny_pin"` do historie a sestře pošle událost `pacient`) a vrátí 401 `{"error": "too many wrong PINs"}`; tablet pak potřebuje nový kód od sestry. Správný PIN nebo odemknutí klíčem počet chyb vynuluje. Pokus se započítá ještě před kontrolou, takže limit neobejdou ani souběžné požadavky. Tablet bez PINu → 409, nejsou to 4 číslice → 400 (pokus se nepočítá).

### `GET /api/pacient/plan`

Poslední schválený plán. Stejnou odpověď dostane sestra pro náhled na `GET /api/pacienti/{id}/plan-pacienta`. Namluvený plán: `GET /api/pacient/hlas`.

```json
{"meni_se": false,
 "schvaleno_at": "2026-11-27T20:41:03.512+01:00",
 "sim_cas": "2026-11-23T21:00:00+01:00",
 "dalsi": "3f1c…",
 "vety": [
   {"id": "…", "oblast": "jidlo_piti", "stav": "ano", "text": "Smíte jíst podle své diety: Racionální (běžná).",
    "zdroje": ["O01"], "jednodussi": ["…"], "cas": null, "od": null, "do": null, "nazev": null, "duvod": null, "lek": null, "vzato": null},
   {"id": "…", "oblast": "jidlo_piti", "stav": "ne", "text": "Od půlnoci (v úterý 24. 11. od 0:00): Nejíst od půlnoci. …",
    "zdroje": ["O05"], "jednodussi": ["…"], "cas": null, "od": "2026-11-24T00:00:00+01:00", "do": null,
    "nazev": "Nejíst od půlnoci", "duvod": "Operace v celkové anestezii.", "lek": null, "vzato": null},
   {"id": "3f1c…", "oblast": "operace", "stav": "ano",
    "text": "Plánovaná operace tříselné kýly: připravuje se. Odvoz na sál: v úterý 24. 11. v 7:30.",
    "zdroje": ["U06"], "jednodussi": ["…"], "cas": "2026-11-24T07:30:00+01:00", "od": null, "do": null,
    "nazev": "Plánovaná operace tříselné kýly", "duvod": null, "lek": null, "vzato": null},
   {"id": "…", "oblast": "leky", "stav": "ano",
    "text": "Nový lék Zolpidem 10 mg (ústy): při potřebě na spaní, nejpozději ve 22:00. Je na: spánek před operací.",
    "zdroje": ["O09"], "jednodussi": ["…"], "cas": null, "od": null, "do": "2026-11-23T22:00:00+01:00",
    "nazev": "Zolpidem 10 mg", "duvod": null,
    "lek": {"cesta": "ústy", "davkovani": "při potřebě na spaní, nejpozději ve 22:00", "ucel": "spánek před operací", "duvod_stavu": null, "novy": true},
    "vzato": false}
 ]}
```

- `sim_cas` je „teď“ pacienta (stejné jako v `GET /api/pacient`). Posun času, který plán nezmění, tak tablet pozná i z `plan` události.
- Věty mají stejná pole jako u sestry (`zdroje`, `cas`, `od`, `do`, `nazev`, `duvod`, `lek`), jen bez `klic`, `poradi` a `text_puvodni`.
- `dalsi` je `id` věty o nejbližší události s potvrzeným `cas` po aktuálním (simulovaném) čase pacienta, pro „Další vás čeká“. `null`, když žádná není nebo když `meni_se`.

- `meni_se: true` = čeká nový koncept; všechny věty o jídle a pití jsou nahrazené „zeptejte se sestry“.
- Bez schváleného plánu: `upozorneni: "Plán dne pro Vás zatím připravujeme. Zeptejte se sestry."` a jen věta o jídle.
- Věty s `oblast: "zmena"` jsou „co se změnilo“ od minulého schváleného plánu, nemají `stav`.

U dítěte je navíc `dite` (jinak `null`) a věty mají `text` a `jednodussi` z **schválené** dětské parafráze, kde nějaká je (jinak původní schválený text). `cas`/`od`/`do`, `nazev`, `duvod` a `lek.*` pak zůstanou jen ty, které dětský text uvádí. Vlastní věty backendu jsou v tykání („Než něco sníš nebo vypiješ, zeptej se sestry.“). Hlas čte totéž.

Věty mají i `reakce` a `nerozumim` (viz plány sestry), aby tablet po obnovení stránky věděl, co pacient už potvrdil, a `vzato` (odškrtnutý lék, `null` = u věty nic odškrtávat nejde).

### `GET /api/pacient/hlas`

Plán namluvený česky jako WAV (Piper, hlas `cs_CZ-jirka-medium`). Hlas čte **jen to, co vrací `GET /api/pacient/plan`**: text si backend bere ze schváleného plánu, z požadavku nikdy. Co tablet nezobrazí (neuvolněný výsledek, koncept), nikdy neuslyší.

| Parametr | Co přečte |
|---|---|
| (žádný) | celý plán: nejdřív `upozorneni`, pak oblasti v pořadí plánu, před každou její název („Co se změnilo.“, „Jídlo a pití.“, „Léky.“ …) |
| `oblast=leky` | věty jedné oblasti bez nadpisu. `oblast=zmena` = „Co se změnilo“ po schválení nového plánu |
| `veta={id}` | jedna věta |
| `veta={id}&varianta=1` | `jednodussi[0]` té věty, pro přečtení po „Nerozumím“ |
| `rychlost=pomaleji` | pro „Pomaleji“, jde s každým z výše uvedených. Výchozí je `normalni` |

```html
<audio src="/api/pacient/hlas?oblast=leky&rychlost=pomaleji" controls></audio>
```

- **Znovu** = přehrát stejnou URL znovu. Audio se cachuje podle textu a rychlosti, podruhé se nesyntetizuje.
- Hlavička `X-Vety` říká, kde v nahrávce začíná každá část, v sekundách jako query string v pořadí čtení: `=0.000&z1=1.520&=4.100&l1=5.300`. Klíč je `id` věty plánu, prázdný u názvu oblasti a `upozorneni`. Tablet podle ní ukazuje čtenou větu (`<audio>` hlavičky nevidí, takže zvuk stahuje přes `fetch`). Odpověď 304 hlavičku nemá, prohlížeč použije tu z cache.
- Odpověď má `ETag` a `Cache-Control: private, no-cache`: prohlížeč se vždycky zeptá, a když se plán nezměnil, dostane 304 bez stahování. Funguje `Range` (Safari ho u `<audio>` potřebuje).
- Po schválení plánu backend celý plán na pozadí namluví v obou rychlostech, takže první přehrání obvykle nečeká. Jinak první přehrání delšího textu chvíli trvá (Piper má 1 CPU).
- Text se pro řeč upraví, význam ne: „v 7:30“ → „v sedm třicet“, „24. 11.“ → „dvacátého čtvrtého listopadu“, „do 0:00“ → „do půlnoci“, „5 mg“ → „5 miligramů“, „4×“ → „čtyřikrát“, „CT“ → „cé té“, závorky jako pauza. Nová zkratka v textech plánu se musí doplnit do `internal/hlas/text.go`.

| Kód | Kdy |
|---|---|
| 400 | neznámá `rychlost` nebo `oblast`, `veta` spolu s `oblast`, `varianta` bez `veta` nebo mimo rozsah `jednodussi` |
| 404 | `veta` není v aktuálním plánu pacienta (plán se mezitím změnil: načíst ho znovu), nebo oblast nemá co přečíst |
| 503 | hlas není k dispozici (Piper neběží nebo není nastavený). Tablet má přečíst `text` přes Web Speech API v prohlížeči (`speechSynthesis`, `lang: "cs-CZ"`, pomaleji `rate: 0.75`) |

Sestra slyší totéž co pacient na `GET /api/pacienti/{id}/hlas` se stejnými parametry (náhled k `plan-pacienta`).

### `POST /api/pacient/otazka`

Pacient napíše otázku vlastními slovy, odpovědí jsou **věty jeho schváleného plánu** (stejné jako v `GET /api/pacient/plan`, včetně dětských textů a „plán se mění“). Nový text se nikdy nevytváří.

```json
{"dotaz": "kdy můžu jíst"}
```

```json
{"odpoved": "veta", "vety": [{"id": "…", "oblast": "jidlo_piti", "text": "Teď nesmíte jíst.", …}]}
```

| `odpoved` | Co ukázat |
| --- | --- |
| `veta` | `vety` (1–4) s nadpisem „Ve vašem plánu je“. Otázka na jídlo nebo dietu má vždy napřed věty lačnění v pořadí plánu, jinak napřed to, co pacienta teprve čeká. |
| `spatne` | otázka popisuje příznak („bolí mě břicho“, „je mi zle“): odkázat na tlačítko „Je mi špatně“. `vety` je prázdné. |
| `nevim` | plán odpověď nemá: „Zeptejte se prosím sestry“. `vety` je prázdné. |

Jak se hledá (IRIS, namespace `FHIRSERVER`, třída `Planno.Otazky`): otázka se převede na embedding (Embedded Python, fastembed, `paraphrase-multilingual-MiniLM-L12-v2`, běží lokálně v IRIS) a v SQL přes `VECTOR_COSINE` se porovná s typickými otázkami ke každé oblasti a s větami pacienta v tabulce `Planno.Veta`. Každá otázka se zapíše do `Planno.Otazka` (pacient, dotaz, odpověď, skóre, čas); nikam mimo nemocniční systém nejde.

400 = prázdný `dotaz` nebo delší než 300 znaků. 503 = IRIS není nastavený (`otazky: false`). 502 = IRIS neodpověděl; tablet ukáže „Teď to nejde. Zeptejte se prosím sestry.“, podrobnosti chyby nedostane.

### `POST /api/pacient/vety/{id}/reakce`

```json
{"typ": "nerozumim"}
```

```json
{"veta_id": "…", "typ": "nerozumim", "pokus": 2,
 "jednodussi": "Lék Ramipril 5 mg (ústy): 1 tableta ráno.",
 "nabidnout_sestru": false, "upozorneni_id": "…"}
```

- `pokus` je kolikáté „Nerozumím“ u téhle věty, `jednodussi` je varianta, kterou teď ukázat (`null`, když už žádná není).
- `nabidnout_sestru: true` od 3. pokusu nebo když varianty došly. Tablet pak nabídne „Zavolat sestru“.
- „Nerozumím“ se sestře ukáže jako upozornění `nerozumi` (u každé věty nejvýš jedno otevřené), „Rozumím“ ho uzavře.
  - Věta se pozná podle `klic`, ne podle id: po schválení nového plánu se otevřené upozornění přesune na stejnou větu nového plánu (`veta_id` se změní), takže ho „Rozumím“ u ní zavře. Když věta z nového plánu zmizela, upozornění se uzavře s `vyridil: "plán se změnil"`.
- Jen pro věty aktuálně schváleného plánu. Věta z nahrazeného plánu vrátí 409 a tablet má plán načíst znovu.
- Když čeká nový koncept (`meni_se`), vrátí 409 i věty `jidlo_piti`: tablet je v tu chvíli nahrazuje „Zeptejte se sestry…“ a jejich varianty už nemusí platit.

### `POST /api/pacient/upozorneni`

```json
{"typ": "je_mi_zle"}
```

`typ`: `je_mi_zle` · `zavolat_sestru` (volitelně `veta_id`, třeba po třetím „Nerozumím“). Nové upozornění vrátí 201 a `"novy": true`. Dokud sestra stejné upozornění nevyřídí, další stisk vrátí to otevřené (200, `"novy": false`) a nové nevytvoří.

### `GET /api/pacient/upozorneni`

Otevřená upozornění tohoto pacienta (stejný tvar jako u sestry), od nejstaršího. Po obnovení stránky z toho tablet pozná, že má dál ukazovat „Sestra o vás ví“ a tlačítko „Odvolat“.

```json
{"upozorneni": [{"id": "82896d95-…", "typ": "je_mi_zle", "vytvoreno_at": "…", "vyrizeno_at": null, …}]}
```

### `POST /api/pacient/upozorneni/{id}/odvolat`

Bez těla. Pacient odvolá své otevřené `je_mi_zle` nebo `zavolat_sestru` („Odvolat, byl to omyl“). Upozornění se nemaže: uzavře se s `vyridil: "pacient: odvoláno"` a sestře přijde `upozorneni_vyrizeno` s `odvolano: true`, takže jí popup zmizí.

```json
{"upozorneni_id": "82896d95-…", "typ": "je_mi_zle", "odvolano": true}
```

409 = sestra ho mezitím vyřídila (nebo už bylo odvolané). 404 = není to upozornění tohoto pacienta. 400 = `nerozumi`, to se uzavírá tlačítkem „Rozumím“.

### `GET /api/pacient/udalosti` (SSE)

| `event` | `data` | Co dělat |
|---|---|---|
| `pripojeno` | — | načíst `/api/pacient/plan` |
| `plan` | `{meni_se}` nebo `{meni_se: false, schvaleno: true}` | načíst `/api/pacient/plan`; po `schvaleno` ukázat „Co se změnilo“ (věty `zmena`) |
| `odparovano` | — | sestra odebrala tablet: ukázat obrazovku s kódem |
| `upozorneni_prijato` | `{upozorneni_id, typ}` | sestra klikla „Jdu tam“: ukázat „Sestra už jde“ |
| `upozorneni_vyrizeno` | `{upozorneni_id, typ, odvolano}` | sestra upozornění vyřídila (`odvolano: false`) nebo ho pacient odvolal z jiného okna: vrátit tlačítko „Je mi špatně“ |
| `vzato` | `{pacient_id, veta_id, ordinace_id, vzato, den}` | sestra odškrtla lék: načíst `/api/pacient/plan` |

Platnost session se kontroluje i během spojení (každých 25 s), takže odpárovaný tablet se odpojí. Když `EventSource` hlásí chybu a `GET /api/pacient` vrací 401, ukázat obrazovku s kódem. Kdyby SSE nešlo, náhradou je načítat plán každých 15–30 s.

## Obrazovky tabletu → API

Všechno je z `GET /api/pacient/plan`. Tablet nic nepočítá ani nedomýšlí: zobrazí `text` věty, podle `stav` ji obarví a podle `cas`/`od` ji zařadí v čase.

| Obrazovka | Co zobrazit |
|---|---|
| **Další vás čeká** | věta s `id == dalsi`: den a čas z `cas`, nadpis z `nazev`, popis z `text`. Při `dalsi: null` sekci skrýt nebo napsat „Zeptejte se sestry“. |
| **Smíte jíst a pít?** | první věta `oblast: "jidlo_piti"` je souhrn (vždy existuje): velká odpověď podle `stav` (`ano` smíte / `ne` nesmíte / `nevime`, `zeptat_se` zeptejte se sestry) a `text`. Další věty `jidlo_piti` jsou jednotlivé pokyny lačnění, seřadit podle `od` (`null` = platí teď). |
| **Plán stravy** | věty `oblast: "dieta"`. Věta s `od` je dieta, která teprve začne, `do` dokdy platí („Do půlnoci“). |
| **Léky** | věty `oblast: "leky"`, `stav: "ano"` = berte, `ne` = neberte (pozastavený lék), `zeptat_se` = zeptejte se. `od` = od kdy, `null` = platí teď; `do` = nejpozději do („Teď, do 22:00“). Název z `nazev`, „jak“ z `lek.davkovani`, „na co“ z `lek.ucel`, „proč“ z `lek.duvod_stavu`, „nový lék“ z `lek.novy`. Premedikace je v `priprava`. U vět s `vzato` různým od `null` ukázat „Vzato“, když je `true`. Pacient sám neodškrtává, to dělá sestra (`PUT /api/vety/{id}/vzato`). |
| **Celý plán** | všechny věty v pořadí `poradi` (oblasti mají pevné pořadí), nahoře věty `oblast: "zmena"` („Nově“, „Změna“, „Už neplatí“). |
| **Nerozumím** | `POST /api/pacient/vety/{id}/reakce`, zobrazit vrácené `jednodussi`; `nabidnout_sestru` = nabídnout „Zavolat sestru“. |
| **Přehrát / Znovu / Pomaleji** | `<audio>` s `GET /api/pacient/hlas`: celý plán bez parametrů, oblast `?oblast=…`, věta `?veta={id}`, „Pomaleji“ přidá `&rychlost=pomaleji`. Při 503 přečíst `text` v prohlížeči. |
| **Zeptejte se** | `POST /api/pacient/otazka` s `dotaz`; ukázat vrácené `vety`, u `spatne` odkaz na „Je mi špatně“, u `nevim` „Zeptejte se sestry“. Jen když `GET /api/pacient` vrací `otazky: true`. |
| **Je mi špatně** | `POST /api/pacient/upozorneni` s `typ: "je_mi_zle"`, „Odvolat“ = `POST /api/pacient/upozorneni/{id}/odvolat`. Po obnovení stránky stav z `GET /api/pacient/upozorneni`. |

Při `meni_se: true` ukázat `upozorneni` nahoře; věty o jídle a pití jsou v tu chvíli nahrazené jednou „zeptejte se sestry“ (bez `id`, nejde na ni reagovat).

**Co API schválně nevrací:**
- zvlášť „smí jíst“ a „smí pít“. Karta je nerozlišuje: „Nic ústy“ je obojí, „Nejíst od půlnoci“ a „Nepít od 5:00“ se liší jen názvem, čajová dieta je pití. Backend by to musel číst z volného textu, a u lačnění (bezpečnostní údaj) se nedomýšlí. Tablet ukáže souhrn a pod ním jednotlivé pokyny s `od`.
- čas jednotlivých dávek léku (Metoprolol „ráno v 6:00“). Je jen ve volném textu `davkovani`/`duvod_stavu`, ne jako čas. Jediné časy jsou `od` a `do` ordinace.
- doplňující popisy typu „jste první na řadě na sále 3“. Jsou jen v interním zápisu historie události, který není psaný pro pacienta.

## FHIR

Převod je v `internal/fhir`. Export používá standardní prvky FHIR R4 všude, kde význam sedí; extensions (`https://modulbit-hjb.github.io/fhir/StructureDefinition/…`) jen pro to, co FHIR nemá: kdy se nemocnice údaj dozvěděla (`znamo_od`, kde nesedí `authoredOn`/`issued`/`recordedDate`), co smí aplikace pacientovi říct (`sdeleni`, `uvolneno_od`) a historii stavů události. Id položek (`O01`, `U03`…) jsou v `identifier` se systémem `…/NamingSystem/polozka-karty`, karta v `…/NamingSystem/karta-id`.

| Karta | FHIR |
|---|---|
| `pacient` | `Patient` (`vek`, `komunikace`, `znamo_od` jako extension; `rocnik` → `birthDate`) |
| `pacient.chronicka_onemocneni` | `Condition`, kategorie `problem-list-item` |
| `pacient.alergie` | `AllergyIntolerance` (i „neudává“, jak to dělá FHIR pro „bez známé alergie“) |
| `pacient.pravidelne_leky` | `MedicationStatement` |
| `hospitalizace`, `dny`, `varianta` | `Encounter` |
| `hospitalizace.pracovni_diagnoza` | `Condition`, kategorie `encounter-diagnosis`, `provisional` |
| `ordinace` `lek`, `infuze` | `MedicationRequest` (`plati` → `active`, `pozastaveno` → `on-hold`) |
| `ordinace` `dieta`, `lacneni` | `NutritionOrder` (kód diety v `oralDiet.type`) |
| ostatní `ordinace` | `ServiceRequest` |
| `udalosti` | `Task` (poslední stav v `businessStatus`, celá `historie` v extension) |
| `vysledky` | `DiagnosticReport` + `Observation` za každou hodnotu (`priznak` → `interpretation` H/L, `ref` → `referenceRange` s textem i `low`/`high`) |
| `pomucky` | `Device` + `DeviceUseStatement` |
| `fiktivni_data` | `meta.security` `HTEST` na Bundlu i na každém zdroji (server Bundle neukládá; import ho bere z Bundlu nebo z `Patient`) |
| schválený plán (jen při zápisu do IRIS) | `CarePlan` `<karta>-plan`: věta = `activity.detail.description`, oblast v `detail.code`, stav věty a zdroje (`O04` → reference na zdroj) v extensions, `supportingInfo` = všechny zdroje |

Údaje doplněné sestrou jdou do IRIS jako součást karty: `S01…` jako vlastní zdroje (`identifier` `polozka-karty` = `S01`) a záznam historie u události z karty s částí `doplneno-sestrou` (= jeho id). Import z IRIS je vynechá, protože aplikace je drží zvlášť (`doplneny_zaznam`) a přidá je ke kartě sama. Jinak by se zdvojily, nebo by karta neprošla (`S…` je v kartě zakázané).

Každý zdroj, který aplikace zapíše, má `meta.tag` `…/CodeSystem/zdroj|planno`. Podle něj zápis pozná, co smí smazat, a import vynechá vlastní `CarePlan` a `Provenance`.

Vzorové karty jako Bundle (to, co vrátí `GET /api/pacienti/{id}/fhir`) jsou v `sample-patients/fhir/`; po změně exportu je přegeneruje `go test ./internal/fhir -run TestVzoryFhir -update`. Bundle „z NIS“ bez našich extensions je `internal/fhir/testdata/nis_bundle.json`.

Export a zpětný import vrátí stejnou kartu (`TestRoundTrip` na všech vzorových kartách). Ztratí se jen `jak_cist` a `upozorneni` (poznámky organizátorů k formátu) a rozdíl mezi prázdnou hodnotou (`""`, `[]`) a chybějícím polem, protože FHIR prázdné hodnoty nezná.

**Transakce pro FHIR server.** `fhir.Transakce` udělá z Bundlu `collection` (nebo `searchset`) `transaction`: každý zdroj `PUT <Typ>/<id>`. Id z exportu jsou stálá, takže reference (`Patient/FIKT-001`) platí i na serveru a opakované odeslání zdroje jen aktualizuje. Z příkazové řádky: `go run ./cmd/fhir-transakce -base <url> <karta nebo bundle>`. Položky, které nová verze karty vynechá, PUT ze serveru nesmaže.

**Lokální IRIS for Health** (FHIR R4 na `http://127.0.0.1:52773/fhir/r4`, Basic `SuperUser`/`SYS`): `docker compose --profile iris up -d iris && scripts/iris_setup.sh && scripts/iris_seed.sh`. Backend ho používá s `IRIS_FHIR_URL` (v compose `http://iris:52773/fhir/r4`), viz [Pacienti z IRIS](#pacienti-z-iris-nis). Seed pošle vzorové karty jako transakce (bez verzí `_komplikace`, ty jde poslat zvlášť jako argument). Zpátky: `Patient/{id}/$everything` + `Task?patient=Patient/{id}` (Task v Patient compartmentu není) dá po importu stejnou kartu.

**Nemocniční systém v demu** zastupuje `go run ./cmd/iris-zapis KARTA.json…`. Zapíše karty do IRIS stejně jako backend (PUT změněného, DELETE toho, co karta už nemá). `-smazat` smaže všechno se štítkem `planno`. Celý scénář pro porotu (pacient z IRIS, schválení → `CarePlan`, „Je mi špatně“ → `Communication`, komplikace z NIS → nový plán a `_history`) projde `python3 -I scripts/iris_demo.py` (Enter mezi kroky, `--rovnou` bez pauz, `API_URL` = backend s `IRIS_FHIR_URL`). Demo smaže data aplikace v IRIS a nahraje je znovu, a v aplikaci archivuje FIKT-005 z minulého běhu.

**Bundle z jiného systému** (NIS) naše extensions nemá. Import pak:
- vezme čas ze standardního prvku (`authoredOn`, `issued`, `recordedDate`, `recordedOn`, `period.start`…), jinak z `meta.lastUpdated`, jinak z `Bundle.timestamp`; bez času údaj odmítne,
- chybějící `sdeleni` doplní nejopatrněji: diagnóza a události `az_po_osobnim_sdeleni`, výsledky `po_uvolneni_lekarem` bez `uvolneno_od` (skryté, dokud je lékař neuvolní),
- historii události složí z aktuálního stavu (jeden záznam),
- vynechá zrušené a ukončené ordinace (`stopped`, `completed`, `cancelled`, `entered-in-error`) a typy zdrojů, které karta nepotřebuje,
- přebírá i `Procedure` (jako událost) a `Observation` bez `DiagnosticReport` (každá jako jeden výsledek),
- id položek složí z předpony a id zdroje (`O-mr-1`), takže nový import téhož Bundlu dá stejná id.

Každou takovou náhradu vrátí ve `varovani`. Kódy NIS (SNOMED, LOINC, ATC) import nepřekládá na kódy karty: dieta z NIS nemá číslo diety FN, `ServiceRequest` bez naší kategorie je ordinace `jine`, `Task` bez našeho kódu událost `jine` (obojí hlásí ve `varovani`). Plán událost `jine` zařadí podle názvu (CT, UZV, sono, RTG… → `ct_uzv`, odběr → `odbery`, konzilium → `konzilia`, jinak `operace`) a zvažovanou `jine` bere při lačnění opatrně jako možný výkon.

## Hodnoty

| Pole | Hodnoty |
|---|---|
| `oblast` | `jidlo_piti`, `dieta`, `mobilita`, `operace`, `priprava`, `konzilia`, `odbery`, `ct_uzv`, `leky`, `vysledky`, `zmena` (v tomto pořadí; `zmena` jsou v plánu první) |
| `stav` věty | `ano`, `ne`, `nevime` (ještě se neví), `zeptat_se` (zeptejte se sestry); u `zmena` chybí |
| `jidlo_piti:stav` | souhrnná věta o jídle, je v plánu vždy |
| `stav` plánu | `koncept`, `schvaleny`, `nahrazeny` |
