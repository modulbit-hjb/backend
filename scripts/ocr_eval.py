"""Compares machine transcripts (go run ./cmd/rukopis precti) with the official *_rukopis_prepis.json.

usage:
    python3 -I scripts/ocr_eval.py --gt-dir .../03_Rukopis OUT/pacient_001_jan_novak.json [...]

The ground truth is found as <gt-dir>/*/<stem of the prediction>_rukopis_prepis.json.
Rows are aligned per sheet by text similarity, so a missed or extra row does not
shift every row after it. Stdlib only.
"""
import argparse
import json
import re
import unicodedata
from difflib import SequenceMatcher
from pathlib import Path


def norm(s: str) -> str:
    s = unicodedata.normalize("NFC", s or "")
    s = s.replace("–", "-").replace("—", "-").replace("„", '"').replace("“", '"')
    return re.sub(r"\s+", " ", s).strip()


def lev(a: str, b: str) -> int:
    if len(a) < len(b):
        a, b = b, a
    prev = list(range(len(b) + 1))
    for i, ca in enumerate(a, 1):
        cur = [i]
        for j, cb in enumerate(b, 1):
            cur.append(min(prev[j] + 1, cur[j - 1] + 1, prev[j - 1] + (ca != cb)))
        prev = cur
    return prev[-1]


def sim(g: dict, p: dict) -> float:
    s = SequenceMatcher(None, norm(g["napsano"]), norm(p["napsano"])).ratio()
    return s + (0.2 if g["cas"] == p.get("cas") else 0)


def zarovnej(gt: list, pred: list) -> list:
    """Needleman–Wunsch over rows; returns (gt_row|None, pred_row|None) pairs."""
    n, m = len(gt), len(pred)
    S = [[0.0] * (m + 1) for _ in range(n + 1)]
    for i in range(1, n + 1):
        for j in range(1, m + 1):
            s = sim(gt[i - 1], pred[j - 1])
            S[i][j] = max(S[i - 1][j], S[i][j - 1], S[i - 1][j - 1] + (s if s >= 0.5 else -1))
    pary, i, j = [], n, m
    while i > 0 or j > 0:
        if i > 0 and j > 0:
            s = sim(gt[i - 1], pred[j - 1])
            if s >= 0.5 and S[i][j] == S[i - 1][j - 1] + s:
                pary.append((gt[i - 1], pred[j - 1])); i -= 1; j -= 1; continue
        if i > 0 and S[i][j] == S[i - 1][j]:
            pary.append((gt[i - 1], None)); i -= 1
        else:
            pary.append((None, pred[j - 1])); j -= 1
    return pary[::-1]


class Skore:
    def __init__(self):
        self.gt = self.pred = self.par = 0
        self.cas = self.pisatel = self.podpis = 0
        self.zn = {"napsano": [0, 0], "plny": [0, 0]}  # [edits, chars]
        self.skrt_gt = self.skrt_nalez = self.skrt_navic = 0
        self.chyby = []

    def pridej(self, pary, kde):
        for g, p in pary:
            self.gt += g is not None
            self.pred += p is not None
            if g is None:
                self.chyby.append((1.0, kde, "NAVÍC", "", p["napsano"])); continue
            if p is None:
                self.chyby.append((1.0, kde, "CHYBÍ", g["napsano"], "")); continue
            self.par += 1
            self.cas += g["cas"] == p["cas"]
            self.pisatel += g["pisatel"] == p["pisatel"]
            self.podpis += norm(g["podpis"]) == norm(p["podpis"])
            for k in self.zn:
                e = lev(norm(g[k]), norm(p[k]))
                self.zn[k][0] += e
                self.zn[k][1] += len(norm(g[k]))
            cer = lev(norm(g["napsano"]), norm(p["napsano"])) / max(1, len(norm(g["napsano"])))
            if cer > 0.02 or g["cas"] != p["cas"]:
                self.chyby.append((cer, kde, f"{g['cas']}→{p['cas']}", g["napsano"], p["napsano"]))
            ma = bool(g.get("preskrtnuto"))
            na = bool(p.get("preskrtnuto")) or p.get("cely_radek_preskrtnut", False)
            self.skrt_gt += ma
            self.skrt_nalez += ma and na
            self.skrt_navic += na and not ma

    def radek(self, jmeno):
        pc = lambda a, b: f"{100 * a / b:5.1f} %" if b else "    – "
        cer = lambda k: f"{100 * self.zn[k][0] / max(1, self.zn[k][1]):5.2f} %"
        return (f"{jmeno:<28} řádky {self.par:>3}/{self.gt:<3} (+{self.pred - self.par} navíc)  "
                f"čas {pc(self.cas, self.par)}  CER napsáno {cer('napsano')}  CER plné {cer('plny')}  "
                f"pisatel {pc(self.pisatel, self.par)}  podpis {pc(self.podpis, self.par)}  "
                f"škrty {self.skrt_nalez}/{self.skrt_gt} (+{self.skrt_navic} falešně)")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--gt-dir", type=Path, required=True)
    ap.add_argument("--chyby", type=int, default=15, help="kolik nejhorších řádků vypsat")
    ap.add_argument("pred", type=Path, nargs="+")
    args = ap.parse_args()

    celkem = Skore()
    tokeny = {"input": 0, "output": 0, "cost": 0.0}
    for pf in args.pred:
        gts = list(args.gt_dir.glob(f"*/{pf.stem}_rukopis_prepis.json"))
        if not gts:
            print(f"{pf.stem}: chybí přepis, přeskakuji"); continue
        gt = json.loads(gts[0].read_text(encoding="utf-8"))
        pred = json.loads(pf.read_text(encoding="utf-8"))
        cena = pred.get("cena") or {}
        tokeny["input"] += cena.get("vstup", 0)
        tokeny["output"] += cena.get("vystup", 0)
        tokeny["cost"] += cena.get("usd", 0)
        s = Skore()
        plisty = {l["list"]: l for l in pred["listy"]}
        for gl in gt["listy"]:
            pl = plisty.get(gl["list"], {"radky": [], "druh": None})
            pary = zarovnej(gl["radky"], pl["radky"])
            kde = f"{pf.stem[:11]} l{gl['list']}"
            s.pridej(pary, kde); celkem.pridej(pary, kde)
            if pl["druh"] != gl["druh"]:
                print(f"  {kde}: druh {gl['druh']} → {pl['druh']}")
        print(s.radek(pf.stem[:28]))
    print(celkem.radek("CELKEM"))
    print(f"tokeny in {tokeny['input']} out {tokeny['output']}, cena ${tokeny['cost']:.4f}")
    print(f"\nNejhorší řádky (CER napsáno):")
    for cer, kde, cas, g, p in sorted(celkem.chyby, key=lambda c: -c[0])[: args.chyby]:
        print(f"  {cer:5.2f}  {kde}  {cas}\n      GT:   {g}\n      OCR:  {p}")


if __name__ == "__main__":
    main()
