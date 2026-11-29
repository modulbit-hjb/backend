# Napojení frontendu (tablet pacienta)

Návod, jak tablet napojit na backend. Přesný popis každého endpointu je v [API.md](API.md), tady je postup a kód, který jde rovnou použít.

## 1. Pustit backend u sebe

Potřeba je Docker (nebo podman) a v repu backendu:

```bash
cp .env.example .env          # stačí nastavit libovolné POSTGRES_PASSWORD
docker compose up -d --build  # backend na http://127.0.0.1:8080
./scripts/seed.sh             # nahraje vzorové pacienty FIKT-001 až 005
```

Tablet ukazuje jen plán, který sestra schválila, a potřebuje párovací kód. Obojí za sestru udělá skript:

```bash
./scripts/tablet.sh FIKT-002 2026-11-23T21:00
```

Posune simulovaný čas pacienta (nepovinné), schválí čekající plán a vypíše šestimístný kód platný 30 minut. Pro jiný okamžik ho stačí pustit znovu s jiným časem, tablet se sám obnoví (viz bod 6). Užitečné okamžiky jsou v `internal/plan/testdata/snapshoty/`, tam je i přesně to, co tablet v daný okamžik dostane.

Po změně schématu (`db/schema.sql`) je potřeba databázi vytvořit znovu: `docker compose down -v`, `docker compose up -d --build`, `./scripts/seed.sh`.

## 2. Proxy ve Vite

Session je v cookie, kterou prohlížeč posílá jen na stejnou adresu, odkud přišla stránka. Frontend proto volá relativní `/api/…` a Vite to přepošle na backend:

```js
// vite.config.js
export default defineConfig({
  plugins: [react()],
  server: { proxy: { '/api': 'http://127.0.0.1:8080' } },
});
```

Cíl proxy nech `127.0.0.1`, ne `localhost`: Node ho může přeložit na IPv6 a backend poslouchá jen na IPv4. V prohlížeči otevírej `http://localhost:5173`.

Na serveru totéž dělá nginx (blok `/api/` v `nginx.conf`, viz modulbit-hjb/.plan#1).

Pozor:
- Lokálně pouštěj `npm run dev` (port 5173), ne `docker compose up` frontendu: ten chce taky port 8080, který už má backend.
- Cookie má `Secure`. Prohlížeč ji uloží na `http://localhost`, ale **ne** na `http://192.168.…:5173` (`vite --host` z tabletu v síti). Párování z reálného tabletu půjde až přes HTTPS (Cloudflare Tunnel).

## 3. Malý klient

```js
// src/api.js
export class Nesparovano extends Error {}

export async function api(cesta, { metoda = 'GET', telo } = {}) {
  const r = await fetch('/api' + cesta, {
    method: metoda,
    headers: telo ? { 'Content-Type': 'application/json' } : undefined,
    body: telo ? JSON.stringify(telo) : undefined,
  });
  if (r.status === 401) throw new Nesparovano();
  const data = await r.json().catch(() => ({}));
  if (!r.ok) throw Object.assign(new Error(data.error || r.statusText), { status: r.status });
  return data;
}

export const ja = () => api('/pacient');
export const plan = () => api('/pacient/plan');
export const sparuj = (kod) => api('/pacient/parovani', { metoda: 'POST', telo: { kod } });
export const reaguj = (vetaId, typ) => api(`/pacient/vety/${vetaId}/reakce`, { metoda: 'POST', telo: { typ } });
export const upozorni = (typ, vetaId) =>
  api('/pacient/upozorneni', { metoda: 'POST', telo: vetaId ? { typ, veta_id: vetaId } : { typ } });
export const mojeUpozorneni = () => api('/pacient/upozorneni');
export const odvolej = (upozorneniId) => api(`/pacient/upozorneni/${upozorneniId}/odvolat`, { metoda: 'POST' });
```

`fetch` na stejnou adresu posílá cookie sám, `credentials` netřeba. Cookie je `HttpOnly`, z JavaScriptu ji nevidíš, a nemusíš.

## 4. Párování

1. Při startu `ja()`. Projde → tablet je spárovaný, ukaž plán. `Nesparovano` → obrazovka s kódem.
2. Kód přijde buď v URL z QR kódu (`?kod=408677`), nebo ho pacient napíše. Pak `sparuj(kod)`; vrátí totéž co `ja()`. Kód z URL po použití smaž (`history.replaceState`).
3. Chyby: 400 = špatný, prošlý nebo použitý kód („Kód neplatí, požádejte sestru o nový“), 429 = moc pokusů, chvíli počkat.
4. Přístupový klíč (#46): když `ja()` vrátí `passkey: false` a `pin: false` (nebo jiný endpoint vrátí 403 `passkey required`), ukaž vytvoření klíče: `POST /api/pacient/passkey/volby` → `navigator.credentials.create()` → `POST /api/pacient/passkey`. Když klíč nejde, PIN přes `POST /api/pacient/pin`. Pak znovu `ja()` a plán. Pole chybí, když backend passkey nemá zapnuté (`PASSKEY_RP_ID`), a pak se nic nevytváří. Pro `npm run dev` dej do `.env` `PASSKEY_RP_ID=localhost` a `PASSKEY_ORIGINS=http://localhost:5173`. Při dalším otevření appky je tablet s klíčem nebo PINem zamčený (`src/zamek.js`, `src/Zamek.jsx`): klíčem `POST /api/pacient/odemknout/volby` → `navigator.credentials.get()` → `POST /api/pacient/odemknout/klic`, PINem `POST /api/pacient/odemknout/pin` (po 5 špatných backend tablet odpáruje).

`ja()` vrací `{karta_id, jmeno, pokoj, sim_cas, vychozi_nastaveni}` (`vychozi_nastaveni` viz API.md, výchozí písmo/kontrast/hlas podle karty). **`sim_cas` je „teď“ pro celou aplikaci:** celý pobyt je simulovaný, takže den/noc, „dnes“ a „zítra“ ber z `sim_cas`, ne z hodin tabletu (`new Date()`). Mění se, když porota posune čas; přijde to jako událost `plan` (bod 6). Aktuální `sim_cas` je i v odpovědi `plan()`, takže `ja()` znovu načítat netřeba.

## 5. Plán → obrazovky

`plan()` vrací seznam vět. Každá věta je hotový text pro pacienta, schválený sestrou: **zobrazuj `text` tak, jak je**, nic z něj nevytahuj a nic nedomýšlej. Struktura je jen v polích:

| Pole | Význam |
|---|---|
| `oblast` | kam věta patří: `jidlo_piti`, `dieta`, `mobilita`, `operace`, `priprava`, `konzilia`, `odbery`, `ct_uzv`, `leky`, `vysledky`, `zmena` |
| `stav` | `ano` (zeleně: smíte / berte / proběhne), `ne` (červeně: nesmíte / neberte / nebude), `nevime` a `zeptat_se` (neutrálně: zeptejte se sestry). U `zmena` chybí. |
| `cas` | kdy událost proběhne (jen potvrzený čas), jinak `null` |
| `od` | odkdy platí pokyn, který ještě nezačal, jinak `null` (= platí teď) |
| `do` | dokdy pokyn platí (ne u lačnění), jinak `null` |
| `zdroje` | id údajů z karty (`O09`, `U06`), pro „odkud to je“ |
| `nazev`, `duvod` | název a důvod z karty, doslova; jen když je text věty obsahuje, jinak `null` |
| `lek` | u léku `{cesta, davkovani, ucel, duvod_stavu, novy}`, každé pole jen když je v textu |
| `jednodussi` | varianty pro „Nerozumím“ |
| `reakce`, `nerozumim` | co už pacient u věty stiskl, pro obarvení po obnovení stránky |
| `vzato` | jen u léku, který jde odškrtnout: `true` vzato dnes / `false` ještě ne; jinak `null`. Odškrtává jen sestra (`PUT /api/vety/{id}/vzato`), tablet jen ukazuje |

Rozdělení na obrazovky, které jde vzít rovnou:

```js
// src/rozdel.js
const PODLE_CASU = (a, b) => (a.od ?? '').localeCompare(b.od ?? ''); // bez `od` (platí teď) první

export function rozdel(p) {
  const v = (o) => p.vety.filter((x) => x.oblast === o);
  const [souhrn, ...pokyny] = v('jidlo_piti');
  return {
    upozorneni: p.upozorneni ?? null,          // „Váš plán se mění…“ nebo „Plán připravujeme…“
    dalsi: p.vety.find((x) => x.id && x.id === p.dalsi) ?? null,
    jidlo: { souhrn, pokyny: pokyny.sort(PODLE_CASU) }, // souhrn existuje vždy
    strava: v('dieta').sort(PODLE_CASU),
    pohyb: v('mobilita').sort(PODLE_CASU),
    leky: v('leky').sort(PODLE_CASU),
    zmeny: v('zmena'),                          // „Nově / Změna / Už neplatí“, ukázat po schválení
    vse: p.vety.filter((x) => x.oblast !== 'zmena'), // Celý plán, už seřazený
  };
}

const fmt = new Intl.DateTimeFormat('cs-CZ', {
  timeZone: 'Europe/Prague', weekday: 'long', day: 'numeric', month: 'numeric', hour: 'numeric', minute: '2-digit',
});
export const kdy = (iso) => (iso ? fmt.format(new Date(iso)) : null); // „úterý 24. 11. 7:30“
```

Jak to sedí na současné obrazovky (data z `src/pacient.js`):

- **Další vás čeká:** nadpis `dalsi.nazev`, velký čas z `kdy(dalsi.cas)`, pod tím `dalsi.text`. Při `dalsi === null` sekci skrýt. Popis typu „Jste první na řadě na sále 3“ je jen v interním zápisu karty, takže ho API nevrací.
- **Smíte jíst a pít?** Velká odpověď podle `jidlo.souhrn.stav` a pod ní `jidlo.souhrn.text`, pak `jidlo.pokyny` (lačnění), každý s časem z `kdy(pokyn.od)` nebo „teď“. API **nevrací** zvlášť „jíst“ a „pít“ s `ted: true/false` jako mock. Pití je v kartě jen ve volném textu pokynu („Nepít od 5:00…“) a backend by si ho musel domýšlet. Místo dvou skupin tedy jedna odpověď a pokyny pod ní.
- **Plán stravy:** `strava`, věta s `od` je dieta, která teprve začne, `do` dokdy platí (`kdy(veta.do)`).
- **Léky:** `stav === 'ano'` = „Vezměte si“, `ne` = „Neberte“ (pozastavený lék), `zeptat_se` = zeptejte se sestry. Čas skupiny z `kdy(lek.od)`, bez `od` platí teď; `veta.do` = „nejpozději do“. Mock rozdělený na `nazev` / `jak` / `naCo` / `proc` / `novy` sedí na `veta.nazev`, `veta.lek.davkovani`, `veta.lek.ucel`, `veta.lek.duvod_stavu`, `veta.lek.novy`; pole, které je `null`, prostě neukazuj (celé je vždy v `text`). Čas jednotlivé dávky („6:00“) API nemá, je jen ve volném textu. Premedikace před operací je v oblasti `priprava`. „Vzato“: odškrtává jen sestra na své stanici (`PUT /api/vety/{id}/vzato`), tablet jen ukazuje `veta.vzato === true` a po události `vzato` si znovu načte `plan()`. Platí pro simulovaný den, druhý den je lék zase neodškrtnutý.
- **Celý plán:** `vse` v pořadí, jak přijde (oblasti mají pevné pořadí). Nadpis podle `oblast`.

**Dítě:** když `plan().dite` (nebo `ja().dite`) není `null`, je pacient dítě (věk z karty pod 18, nebo přepnula sestra). `text` a `jednodussi` jsou pak schválená dětská parafráze (tykání, podle profilu `dite.profil`: `strach_krev`, `citlivy`, `autismus`), kde ji sestra schválila, jinak původní schválený text. Zobrazuj je stejně jako u dospělého, jen v dětském vzhledu (maskot Polštík). Pole z karty (`nazev`, `lek.*`, časy) jsou jen ta, která dětský text uvádí. Detail v `API.md`, sekce Dětský režim.

Když `meni_se === true`, ukaž `upozorneni` nahoře. Věty o jídle a pití jsou v tu chvíli nahrazené jednou „Zeptejte se sestry, co teď smíte jíst a pít.“ Ta nemá `id`, takže u ní „Nerozumím“ neukazuj.

## 6. Živé změny (SSE)

```js
// src/zive.js
import { ja, Nesparovano } from './api.js';

export function poslouchej({ obnov, obnovUpozorneni, odparovano }) {
  const es = new EventSource('/api/pacient/udalosti');
  es.addEventListener('pripojeno', obnov);   // po každém (znovu)připojení
  es.addEventListener('plan', obnov);        // nový koncept, schválení, posun času
  es.addEventListener('odparovano', () => { es.close(); odparovano(); });
  es.addEventListener('upozorneni_vyrizeno', obnovUpozorneni); // sestra vyřídila → vrátit „Je mi špatně“
  es.onerror = () => ja().catch((e) => { if (e instanceof Nesparovano) { es.close(); odparovano(); } });
  return () => es.close();
}
```

`obnov` = znovu `ja()` a `plan()`, `obnovUpozorneni` = znovu `mojeUpozorneni()`. `EventSource` se po výpadku připojuje sám a po připojení přijde `pripojeno`, takže nic nepropadne. Data `plan` události jsou jen nápověda (`{meni_se}`, po schválení `{schvaleno: true}`, pak ukaž `zmeny`); pravda je vždy v `plan()`.

## 7. Tlačítka

- **Rozumím:** `reaguj(veta.id, 'rozumim')`.
- **Nerozumím:** `reaguj(veta.id, 'nerozumim')` vrátí `{jednodussi, pokus, nabidnout_sestru}`. Místo textu věty ukaž `jednodussi`. Když je `nabidnout_sestru` (po 3. pokusu nebo když varianty došly), nabídni „Zavolat sestru“: `upozorni('zavolat_sestru', veta.id)`.
- **Je mi špatně:** `upozorni('je_mi_zle')` vrátí `{upozorneni: {id, …}, novy}`. Opakovaný stisk nové upozornění nevytvoří, dokud ho sestra nevyřídí (`novy: false`). „Odvolat, byl to omyl“ = `odvolej(upozorneni.id)`; 409 znamená, že ho sestra už vyřídila, tlačítko tedy stejně vrať. Po obnovení stránky `mojeUpozorneni()`: je-li v seznamu `je_mi_zle`, ukaž rovnou „Sestra o vás ví“ s jeho `id`.
- **Zeptejte se:** jen když `ja().otazky`. `POST /api/pacient/otazka {dotaz}` vrátí `{odpoved, vety}`: `veta` = ukaž `vety` (věty plánu, nic nového), `spatne` = odkaž na „Je mi špatně“, `nevim` = „Zeptejte se sestry“. 502/503 = „Teď to nejde, zeptejte se sestry“. Hotové v `src/ZeptatSe.jsx`.
- **409** u reakce = plán se mezitím změnil: načti `plan()` znovu a reakci nehlas jako chybu.

## 8. Rychlá kontrola bez frontendu

```bash
./scripts/tablet.sh FIKT-002 2026-11-23T21:00       # vypíše kód
curl -c /tmp/c -H 'Content-Type: application/json' -d '{"kod":"KÓD"}' http://localhost:8080/api/pacient/parovani
curl -b /tmp/c http://localhost:8080/api/pacient/plan
curl -b /tmp/c -N http://localhost:8080/api/pacient/udalosti   # nech běžet a pusť tablet.sh s jiným časem
```
