"""Scores cards made by `go run ./cmd/rukopis karta` from the official transcripts against the
organisers' cards. The transcript's "zdroj" says which card item every row is, so
for each row we can compare what the converter decided with the real card.

usage:
    python3 -I scripts/karta_eval.py --gt-dir .../03_Rukopis --karty sample-patients OUT/pacient_001_jan_novak.json [...]

Stdlib only.
"""
import argparse
import json
from itertools import combinations
from pathlib import Path


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--gt-dir", type=Path, required=True)
    ap.add_argument("--karty", type=Path, required=True)
    ap.add_argument("karta", type=Path, nargs="+")
    args = ap.parse_args()

    tot = {k: [0, 0] for k in ("typ ordinace", "ukončení ordinace", "typ události", "stav v historii", "sdělení")}
    par = [0, 0, 0]  # same-event pairs: both, only ours, only real
    for f in args.karta:
        gen = json.loads(f.read_text(encoding="utf-8"))
        prepis = json.loads(next(args.gt_dir.glob(f"*/{f.stem}_rukopis_prepis.json")).read_text(encoding="utf-8"))
        ref = json.loads((args.karty / f"{f.stem}.json").read_text(encoding="utf-8"))
        refid = {x["id"]: x for sec in ("ordinace", "udalosti") for x in ref[sec]}
        genid = {x["id"]: x for sec in ("ordinace", "udalosti") for x in gen[sec]}

        zdroj = {}
        for lst in prepis["listy"]:
            for i, r in enumerate(lst["radky"], 1):
                zdroj[f"L{lst['list']}R{i}"] = r["zdroj"]
        nase = {}  # row -> (our item id, index in historie)
        for gid, rids in gen["prevod"]["puvod"].items():
            for j, rid in enumerate(rids):
                nase[rid] = (gid, j)

        s = {k: [0, 0] for k in tot}

        def bod(k, ok):
            s[k][0] += bool(ok)
            s[k][1] += 1

        for rid, z in zdroj.items():
            if rid not in nase:
                continue
            gid, j = nase[rid]
            g = genid[gid]
            rid_ref, _, idx = z.partition("#historie[")
            r = refid.get(rid_ref)
            if r is None:
                continue
            if rid_ref.startswith("O"):
                bod("typ ordinace", g["typ"] == r["typ"])
                bod("ukončení ordinace", (g.get("platnost_do") is None) == (r.get("platnost_do") is None))
            else:
                bod("typ události", g["typ"] == r["typ"])
                bod("sdělení", g["sdeleni"] == r["sdeleni"])
                hr = r["historie"][int(idx.rstrip("]"))]
                bod("stav v historii", g["historie"][j]["stav"] == hr["stav"])

        # Grouping of dekurz rows: pairs of rows that share an event.
        dek = [rid for rid, z in zdroj.items() if z.startswith("U") and rid in nase]
        p = [0, 0, 0]
        for a, b in combinations(dek, 2):
            my = nase[a][0] == nase[b][0]
            oni = zdroj[a].split("#")[0] == zdroj[b].split("#")[0]
            if my and oni:
                p[0] += 1
            elif my:
                p[1] += 1
            elif oni:
                p[2] += 1
        for i in range(3):
            par[i] += p[i]
        for k in tot:
            tot[k][0] += s[k][0]
            tot[k][1] += s[k][1]
        print(radek(f.stem[:28], s, p, len(gen["prevod"]["ke_kontrole"])))
    print(radek("CELKEM", tot, par, None))


def radek(jmeno, s, p, kontrola):
    pc = lambda a, b: f"{100 * a / b:5.1f} %" if b else "   – "
    prec = p[0] / (p[0] + p[1]) if p[0] + p[1] else 1
    rec = p[0] / (p[0] + p[2]) if p[0] + p[2] else 1
    out = f"{jmeno:<28} " + "  ".join(f"{k} {pc(*v)}" for k, v in s.items())
    out += f"  seskupení P {100 * prec:4.0f} % R {100 * rec:4.0f} %"
    if kontrola is not None:
        out += f"  ke kontrole {kontrola}"
    return out


if __name__ == "__main__":
    main()
