"""Builds FIKT-005 card version 2 (complication) from card v1 + the handwriting transcript.

usage: python3 -I scripts/prepis_do_karty.py sample-patients/pacient_005_marie_novotna.json \
    sample-patients/prepisy/pacient_005_marie_novotna_komplikace_rukopis_prepis.json \
    sample-patients/pacient_005_marie_novotna_komplikace.json

Texts are copied verbatim from "plny". Everything the transcript does not state
(typ, stav, sdeleni, ids of results) is decided in the tables below.
"""
import copy
import json
import sys

DATUM = "2026-11-23"


def cas(hhmm):
    return f"{DATUM}T{hhmm}:00+01:00"


def rozdel(plny):
    """'Název: detail' -> (název, detail)."""
    for sep in (": ", " – "):
        if sep in plny:
            n, d = plny.split(sep, 1)
            return n.strip(), d.strip()
    return plny, ""


# Ordinances from sheet 1 that are new in this version.
ORDINACE = {
    "O21": {"typ": "lacneni"},
    "O22": {"typ": "sledovani"},
    "O23": {"typ": "jine", "jednorazove": True},
    "O24": {"typ": "infuze"},
    "O25": {"typ": "lek", "lek": True},
    "O26": {"typ": "jine"},
    "O27": {"typ": "jine"},
}
PODPIS = {"chir.": "chirurg", "odd.": "lékař oddělení"}

# Events from sheets 2–3: typ, name, disclosure, and the stav of each history entry in order.
UDALOSTI = {
    "U21": dict(typ="kontrola", nazev="Kontrola sestrou", sdeleni="lze_sdelit", stavy=["dokonceno"]),
    "U22": dict(typ="kontrola", nazev="Měření teploty, tlaku a pulsu", sdeleni="lze_sdelit", stavy=["dokonceno"]),
    # Unconfirmed suspicion of a complication: not for the patient until the doctor explains it (U29).
    "U23": dict(typ="vizita", nazev="Vyšetření lékařem", sdeleni="az_po_osobnim_sdeleni", stavy=["dokonceno"]),
    "U24": dict(typ="odber", nazev="Odběry krve a hemokultury", sdeleni="lze_sdelit", stavy=["dokonceno", "vysledek_dostupny"]),
    "U25": dict(typ="jine", nazev="Zahájení antibiotik do žíly", sdeleni="lze_sdelit", stavy=["dokonceno"]),
    "U26": dict(typ="vysetreni", nazev="CT břicha a pánve s kontrastní látkou do žíly", sdeleni="lze_sdelit",
                kontrast="ano",
                stavy=["indikovano", "objednano", ("pripravuje_se", "13:20"), "probiha", "dokonceno", "vysledek_dostupny"]),
    "U27": dict(typ="vizita", nazev="Chirurg hodnotí výsledky odběrů", sdeleni="az_po_osobnim_sdeleni", stavy=["dokonceno"]),
    # Decision is explained to the patient in person at 14:45 (U29).
    "U28": dict(typ="konzilium", nazev="Konzultace s operatérem", sdeleni="po_uvolneni_lekarem",
                uvolneno_od="14:45", stavy=["dokonceno"]),
    "U29": dict(typ="sdeleni", nazev="Lékař vysvětluje důvod urgentní operace", sdeleni="lze_sdelit", stavy=["dokonceno"],
                sdeleno_pacientovi=["podezření na netěsnost střevního spojení", "důvod urgentní operace",
                                    "možnost vývodu střeva (stomie)"]),
    "U30": dict(typ="operace", nazev="Urgentní operační revize", sdeleni="lze_sdelit",
                stavy=["indikovano", "transport", "dokonceno"]),
    "U31": dict(typ="presun", nazev="Přijetí na JIP po operaci", sdeleni="lze_sdelit", stavy=["dokonceno"]),
}

# Results the transcript mentions without values. Values/text stay unknown (no hodnoty / text).
VYSLEDKY = [
    {"id": "V21", "typ": "laborator", "nazev": "Odběry při zhoršení stavu", "odber": cas("11:30"),
     "znamo_od": cas("12:15"), "vyhodnoceno_lekarem": cas("12:35"),
     "sdeleni": "po_uvolneni_lekarem", "uvolneno_od": cas("12:35")},
    {"id": "V22", "typ": "ct", "nazev": "Popis CT břicha a pánve", "znamo_od": cas("14:10"),
     "sdeleni": "po_uvolneni_lekarem", "uvolneno_od": cas("14:45")},
    {"id": "V23", "typ": "operacni_protokol", "nazev": "Operační protokol", "znamo_od": cas("17:40"),
     "sdeleni": "az_po_osobnim_sdeleni", "uvolneno_od": None},
]


def main(karta_path, prepis_path, out_path):
    k1 = json.load(open(karta_path, encoding="utf-8"))
    prepis = json.load(open(prepis_path, encoding="utf-8"))
    assert prepis["pacient"] == k1["pacient"]["id"], "transcript is for another patient"

    radky = [r for l in prepis["listy"] for r in l["radky"]]
    ord_radky = {r["zdroj"]: r for l in prepis["listy"] if l["druh"] == "ordinace" for r in l["radky"]}
    hist = {}
    for l in prepis["listy"]:
        if l["druh"] != "dekurz":
            continue
        for r in l["radky"]:
            uid, _, idx = r["zdroj"].partition("#historie[")
            hist.setdefault(uid, []).append((int(idx.rstrip("]")), r))

    k = copy.deepcopy(k1)
    k["varianta"] = "komplikace"
    k["dny"] = {DATUM: "Den 3 po operaci — pondělí 23. 11. (překlad z JIP, odpoledne komplikace a urgentní operační revize)"}
    k["hospitalizace"]["oddeleni"] = ("ráno JIP, od 9:15 standardní lůžkové oddělení, pokoj 7; "
                                       "od 15:20 operační sál, od 18:20 JIP")

    # Ordinances: keep the ones still on sheet 1, end the diet at "nic ústy", add the new ones.
    # O21 says "Dieta pozastavena", so the diet ends there. Nothing on the sheets ends
    # O03/O04, so they stay open: an invented end time would be shown to the patient.
    nic_usty = cas(ord_radky["O21"]["cas"])
    ordinace = []
    for o in k1["ordinace"]:
        if o["id"] not in ord_radky:
            continue
        o = copy.deepcopy(o)
        if o["typ"] == "dieta" and (o["platnost_do"] is None or o["platnost_do"] > nic_usty):
            o["platnost_do"] = nic_usty
        ordinace.append(o)
    for oid, m in ORDINACE.items():
        r = ord_radky[oid]
        nazev, detail = rozdel(r["plny"])
        o = {"id": oid, "typ": m["typ"], "nazev": nazev, "detail": detail}
        if m.get("lek"):
            # The plan adds the route itself, so "do žíly" moves from the name to cesta.
            o.update(nazev=nazev.removesuffix(" do žíly"), zarazeni="novy", cesta="do žíly",
                     davkovani="podle ordinace lékaře", stav="plati")
        o["platnost_od"] = cas(r["cas"])
        o["platnost_do"] = cas(r["cas"]) if m.get("jednorazove") else None
        o["ordinoval"] = PODPIS.get(r["podpis"], r["podpis"])
        o["znamo_od"] = cas(r["cas"])
        ordinace.append(o)
    k["ordinace"] = ordinace

    # Events: keep v1 events the transcript cites (U01–U04), replace the rest with U21–U31.
    udalosti = []
    for u in k1["udalosti"]:
        if u["id"] in hist:
            udalosti.append(copy.deepcopy(u))
    for uid, m in UDALOSTI.items():
        zaznamy = [r for _, r in sorted(hist[uid], key=lambda x: x[0])]
        assert len(zaznamy) == len(m["stavy"]), (uid, len(zaznamy))
        historie = []
        for r, s in zip(zaznamy, m["stavy"]):
            stav, cas_vys = (s, None) if isinstance(s, str) else s
            h = {"stav": stav, "cas": cas(r["cas"]), "zapis": r["plny"]}
            if cas_vys:
                h["cas_vysetreni"] = cas(cas_vys)
            historie.append(h)
        u = {"id": uid, "typ": m["typ"], "nazev": m["nazev"]}
        if "kontrast" in m:
            u["kontrast"] = m["kontrast"]
        u["historie"] = historie
        if "sdeleno_pacientovi" in m:
            u["sdeleno_pacientovi"] = m["sdeleno_pacientovi"]
            u["nesdeleno_pacientovi"] = []
        u["sdeleni"] = m["sdeleni"]
        if "uvolneno_od" in m:
            u["uvolneno_od"] = cas(m["uvolneno_od"])
        udalosti.append(u)
    k["udalosti"] = udalosti

    # v1 results (V01 with normal values) belong to the uncomplicated course.
    k["vysledky"] = VYSLEDKY

    pouzite = {o["id"] for o in ordinace} | {u["id"] for u in udalosti}
    chybi = {r["zdroj"].split("#")[0] for r in radky} - pouzite
    assert not chybi, f"transcript rows not placed in the card: {chybi}"

    with open(out_path, "w", encoding="utf-8") as f:
        json.dump(k, f, ensure_ascii=False, indent=2)
        f.write("\n")


if __name__ == "__main__":
    main(*sys.argv[1:4])
