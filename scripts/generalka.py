"""Generálka tvrdých pravidel proti běžícímu backendu (jen čte: GET okamziky, nahled, karta).

Spuštění: python3 scripts/generalka.py [FIKT-001 FIKT-002 …]  (bez argumentu všichni aktivní pacienti)
Backend na http://127.0.0.1:8080 (proměnná API_URL to změní).

Pro každého pacienta projde všechny okamžiky dne a u každého plánu zkontroluje:
  1. jídlo a pití: souhrn (jidlo_piti:stav) existuje a u ne/nevime/zeptat_se nikde neříká „smíte jíst“
  2. zdroje: každá věta má zdroje a každý zdroj v čase T už existoval (znamo_od / první krok historie <= T)
  3. citlivé: text z nesdeleno_pacientovi se nikdy neobjeví (věta ani jednodušší varianty)
  4. výsledky po_uvolneni_lekarem: věta s jeho id až od uvolneno_od
  5. časy: každý čas H:MM ve větě je někde v kartě (jako čas záznamu nebo v textu)
  6. potvrzený čas: `cas` věty odpovídá cas_vysetreni / cas události v kartě
  7. dávky: každé „N mg/ml/g“ ve větě je někde v kartě
"""
import json
import re
import urllib.parse
import sys
import urllib.request
from datetime import datetime
from zoneinfo import ZoneInfo

import os

API = os.environ.get("API_URL", "http://127.0.0.1:8080").rstrip("/") + "/api"
TZ = ZoneInfo("Europe/Prague")


def get(cesta):
    with urllib.request.urlopen(API + cesta) as r:
        return json.load(r)


def ts(s):
    return datetime.fromisoformat(s) if s else None


def hm(d):
    return f"{d.hour}:{d.minute:02d}"


def vsechny_retezce(x):
    if isinstance(x, str):
        yield x
    elif isinstance(x, dict):
        for v in x.values():
            yield from vsechny_retezce(v)
    elif isinstance(x, list):
        for v in x:
            yield from vsechny_retezce(v)


def casy_v_karte(karta):
    out = set()
    for s in vsechny_retezce(karta):
        for m in re.finditer(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(?::\d{2})?(?:[+-]\d{2}:\d{2}|Z)?", s):
            try:
                out.add(hm(ts(m.group(0).replace("Z", "+00:00")).astimezone(TZ)))
            except ValueError:
                pass
        for m in re.finditer(r"\b(\d{1,2})[:.](\d{2})\b", s):
            out.add(f"{int(m.group(1))}:{m.group(2)}")
        for m in re.finditer(r"\bv (\d{1,2})\b(?![.:,]\d)", s):  # „v 6 hodin“
            out.add(f"{int(m.group(1))}:00")
    return out


def kdy_existuje(karta):
    """id údaje → od kdy o něm nemocnice ví."""
    out = {}
    for sekce in ("ordinace", "vysledky", "pomucky"):
        for z in karta.get(sekce) or []:
            out[z["id"]] = ts(z.get("znamo_od"))
    for u in karta.get("udalosti") or []:
        h = [ts(x.get("cas")) for x in u.get("historie") or [] if x.get("cas")]
        out[u["id"]] = min(h) if h else None
    out[karta["pacient"]["id"]] = ts(karta["pacient"].get("znamo_od"))
    return out


SMITE_JIST = re.compile(r"(?<!jestli )(?<!zda )(?<!co )\b(smíte (normálně )?jíst|můžete jíst)\b", re.I)


def zkontroluj(pacient):
    pid = pacient["id"]
    karta = get(f"/pacienti/{pid}/karta")["karta"]
    okamziky = get(f"/pacienti/{pid}/okamziky")["okamziky"]
    existuje = kdy_existuje(karta)
    casy = casy_v_karte(karta)
    texty_karty = " ".join(vsechny_retezce(karta)).lower()
    potvrzene = set()
    for u in karta.get("udalosti") or []:
        for h in u.get("historie") or []:
            for k in ("cas_vysetreni", "cas"):
                if h.get(k):
                    potvrzene.add(ts(h[k]))
        if u.get("cas_vysetreni"):
            potvrzene.add(ts(u["cas_vysetreni"]))
    nesdelene = [s for s in vsechny_retezce([x.get("nesdeleno_pacientovi") for x in karta.get("udalosti", []) + karta.get("vysledky", [])]) if s]
    uvolneni = {v["id"]: ts(v.get("uvolneno_od")) for v in karta.get("vysledky") or [] if v.get("sdeleni") == "po_uvolneni_lekarem"}
    ids_sestry = set()  # S01… (doplněné sestrou) – existují, ale nejsou v kartě

    chyby, pocet = [], 0
    for t in okamziky:
        T = ts(t)
        try:
            plan = get(f"/pacienti/{pid}/nahled?t={urllib.parse.quote(t)}")
        except Exception as e:  # noqa: BLE001
            chyby.append((t, "nahled", str(e)))
            continue
        vety = plan.get("vety") or []
        pocet += 1
        souhrn = [v for v in vety if v.get("klic") == "jidlo_piti:stav" or (v["oblast"] == "jidlo_piti")]
        if not souhrn:
            chyby.append((t, "lacneni", "chybí věta o jídle a pití"))
        for v in vety:
            texty = [v["text"], *(v.get("jednodussi") or [])]
            if v["oblast"] == "jidlo_piti" and v.get("stav") in ("ne", "nevime", "zeptat_se"):
                for x in texty:
                    if SMITE_JIST.search(x):
                        chyby.append((t, "lacneni", f"stav {v['stav']} ale text: {x}"))
            if v["oblast"] != "zmena" and not v.get("zdroje"):
                chyby.append((t, "zdroje", f"věta bez zdroje: {v['text'][:80]}"))
            for z in v.get("zdroje") or []:
                if re.match(r"^S\d+$", z):
                    ids_sestry.add(z)
                    continue
                if z not in existuje:
                    chyby.append((t, "zdroje", f"neznámý zdroj {z}: {v['text'][:60]}"))
                elif existuje[z] and existuje[z] > T:
                    chyby.append((t, "zdroje", f"{z} známo až {existuje[z]}: {v['text'][:60]}"))
                if z in uvolneni and uvolneni[z] and uvolneni[z] > T and v["oblast"] == "vysledky":
                    chyby.append((t, "citlive", f"{z} uvolněno až {uvolneni[z]}: {v['text'][:60]}"))
            for x in texty:
                low = x.lower()
                for n in nesdelene:
                    kus = n.lower()[:40]
                    if len(kus) >= 15 and kus in low:
                        chyby.append((t, "citlive", f"nesdělený text ve větě: {x[:80]}"))
                for m in re.finditer(r"\b(\d{1,2}):(\d{2})\b", x):
                    c = f"{int(m.group(1))}:{m.group(2)}"
                    if c not in casy and c != "0:00":
                        chyby.append((t, "cas", f"čas {c} není v kartě: {x[:80]}"))
                for m in re.finditer(r"\b(\d+(?:[,.]\d+)?)\s?(mg|ml|g|mmol|IU|j\.)\b", x):
                    if m.group(1) not in texty_karty:
                        chyby.append((t, "davka", f"{m.group(0)} není v kartě: {x[:80]}"))
            if v.get("cas") and ts(v["cas"]) not in potvrzene:
                chyby.append((t, "potvrzeny_cas", f"cas {v['cas']} není potvrzený čas v kartě: {v['text'][:60]}"))
    return pocet, chyby


def main():
    pacienti = get("/pacienti")["pacienti"]
    vyber = sys.argv[1:]
    celkem = 0
    for p in pacienti:
        if vyber and p["karta_id"] not in vyber:
            continue
        pocet, chyby = zkontroluj(p)
        # stejná chyba v mnoha okamžicích → jednou, s prvním časem
        videne = {}
        for t, druh, popis in chyby:
            videne.setdefault((druh, popis), t)
        print(f"\n== {p['karta_id']} {p['jmeno']}: {pocet} okamžiků, {len(videne)} různých nálezů")
        for (druh, popis), t in sorted(videne.items(), key=lambda x: x[1]):
            print(f"   [{druh}] od {t[11:16]} {t[8:10]}.: {popis}")
        celkem += len(videne)
    print(f"\nCelkem různých nálezů: {celkem}")
    sys.exit(1 if celkem else 0)


if __name__ == "__main__":
    main()
