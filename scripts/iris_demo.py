"""Demo of the IRIS integration (InterSystems challenge), step by step.

A patient comes from the hospital system (IRIS) into the app, the nurse
approves the plan, IRIS gets it back as CarePlan, the patient presses
"Je mi špatně" on the tablet (Communication), and a complication entered in
the hospital system reaches the plan.

usage: python3 -I scripts/iris_demo.py [--rovnou]
  --rovnou   no pauses between steps (otherwise Enter continues)

Needs the backend with IRIS_FHIR_URL and IRIS running with the FHIR server
(docker compose --profile iris up -d; scripts/iris_setup.sh). It resets the
demo data: deletes everything the app wrote to IRIS, writes the sample cards
again and archives FIKT-005 in the app if it is there.
  API_URL        backend (default http://127.0.0.1:8080)
  IRIS_FHIR_URL  FHIR server as this script reaches it (default http://127.0.0.1:52773/fhir/r4)
"""
import base64
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.request

API = os.environ.get("API_URL", "http://127.0.0.1:8080").rstrip("/") + "/api"
FHIR = os.environ.get("IRIS_FHIR_URL", "http://127.0.0.1:52773/fhir/r4").rstrip("/")
USER = os.environ.get("IRIS_USER", "SuperUser")
AUTH = "Basic " + base64.b64encode((USER + ":" + os.environ.get("IRIS_PASSWORD", "SYS")).encode()).decode()
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
KARTA = "FIKT-005"
SESTRA = "Jana Nováková"
ROVNOU = "--rovnou" in sys.argv[1:]


def volej(url, metoda="GET", telo=None, fhir=False, cookie=None):
    data = None if telo is None else json.dumps(telo).encode()
    r = urllib.request.Request(url, data=data, method=metoda)
    if data is not None:
        r.add_header("Content-Type", "application/json")
    if fhir:
        r.add_header("Authorization", AUTH)
        r.add_header("Accept", "application/fhir+json")
    if cookie:
        r.add_header("Cookie", cookie)
    try:
        with urllib.request.urlopen(r, timeout=60) as o:
            t = o.read()
            return o.status, (json.loads(t) if t else None), o.headers
    except urllib.error.HTTPError as e:
        t = e.read()
        try:
            return e.code, json.loads(t), e.headers
        except ValueError:
            return e.code, {"error": t.decode(errors="replace")}, e.headers


def api(cesta, metoda="GET", telo=None, cookie=None, ok=(200, 201)):
    st, d, h = volej(API + cesta, metoda, telo, cookie=cookie)
    if st not in ok:
        sys.exit(f"\n{metoda} {cesta}: HTTP {st} {d}")
    return d, h


def iris(cesta):
    return volej(FHIR + "/" + cesta, fhir=True)[:2]


def krok(n, nadpis):
    if n > 1 and not ROVNOU:
        input("\n  [Enter] další krok ")
    print(f"\n{n}. {nadpis}")
    print("   " + "─" * (len(nadpis) + 2))


def rekni(*radky):
    for r in radky:
        print("   " + r)


def pockej_na_zapis(pacient, pred):
    """Waits for the backend's background write to IRIS that started after pred."""
    for _ in range(300):
        d, _ = api(f"/pacienti/{pacient}/iris")
        if d.get("cas", "") > pred and d.get("probiha") == 0:
            return d
        time.sleep(0.1)
    sys.exit("   zápis do IRIS nedoběhl do 30 s")


def ted():
    d, _ = api(f"/pacienti/{PACIENT}/iris")
    return d.get("cas", "")


def souhrn(d):
    if d.get("chyba"):
        return "chyba: " + d["chyba"]
    s = d["souhrn"]
    if not s["odeslano"]:
        return f"nic nového ({s['beze_zmeny']} zdrojů beze změny)"
    return f"zapsáno {len(s['zapsano'])}, smazáno {len(s['smazano'])}, beze změny {s['beze_zmeny']}"


def nis(*karty):
    """The hospital system writes cards to IRIS (cmd/iris-zapis)."""
    out = subprocess.run(["go", "run", "./cmd/iris-zapis", *karty], cwd=ROOT, capture_output=True, text=True)
    if out.returncode:
        sys.exit(out.stderr)
    return out.stdout.strip().splitlines()


def schval():
    pl, _ = api(f"/pacienti/{PACIENT}/plany")
    k = pl["koncept"]
    if not k:
        sys.exit("   žádný koncept ke schválení")
    pred = ted()
    api(f"/plany/{k['id']}/schvalit", "POST", {"schvalil": SESTRA})
    return k, pockej_na_zapis(PACIENT, pred)


def careplan():
    st, cp = iris(f"CarePlan/{KARTA}-plan")
    if st != 200:
        sys.exit(f"   CarePlan v IRIS není ({st})")
    return cp


# ---------------------------------------------------------------------------

st, d, _ = volej(API + "/iris/pacienti")
if st == 503:
    sys.exit("Backend běží bez IRIS_FHIR_URL. Nastav ho (v compose http://iris:52773/fhir/r4) a restartuj backend.")
if st != 200:
    sys.exit(f"Backend na {API} neodpovídá správně: HTTP {st} {d}")
if iris("metadata")[0] != 200:
    sys.exit(f"IRIS na {FHIR} neodpovídá. Spusť: docker compose --profile iris up -d iris && scripts/iris_setup.sh")

print(f"Demo: IRIS (FHIR R4 na {FHIR}) ↔ Planno ({API})")

krok(1, "Nemocniční systém: 5 pacientů v IRIS")
rekni(*[r.split("/")[-1] for r in nis("-smazat")])
for r in nis(*[f"sample-patients/{f}" for f in sorted(os.listdir(os.path.join(ROOT, "sample-patients")))
               if f.startswith("pacient_") and f.endswith(".json") and "_komplikace" not in f]):
    rekni(r.split("/")[-1])
_, d = iris("Patient?_summary=count")
rekni(f"→ v IRIS je {d.get('total')} pacientů (Patient), každý s hospitalizací, ordinacemi, událostmi a výsledky")

krok(2, "Sestra otevře „Přidat pacienta → Z nemocničního systému“")
seznam, _ = api("/iris/pacienti")
for p in seznam["pacienti"]:
    h = p["hospitalizace"] or {}
    v = p["v_aplikaci"]
    stav = f"už v aplikaci (v{v['verze_karty']})" if v and not v["archivovany"] else "nový"
    rekni(f"{p['jmeno']:<18} {p.get('rocnik') or '':<5} pokoj {h.get('pokoj') or '–':<3} {p['fhir_id']:<9} {stav}")

krok(3, f"Sestra vybere Marii Novotnou ({KARTA}) → import z IRIS")
for p in seznam["pacienti"]:
    if p["fhir_id"] == KARTA and p["v_aplikaci"] and not p["v_aplikaci"]["archivovany"]:
        api(f"/pacienti/{p['v_aplikaci']['pacient_id']}/archivovat", "POST", {"kdo": "demo"})
        rekni("(pacientka z minulého běhu dema archivována)")
imp, _ = api(f"/iris/pacienti/{KARTA}/import", "POST", {})
PACIENT = imp["pacient_id"]
rekni(f"→ karta {imp['karta_id']} verze {imp['verze']}, plán: {imp['prepocet']['vysledek']}",
      "  ($everything + Task z IRIS → FHIR import → karta → plán dne)")

krok(4, f"Sestra plán zkontroluje a schválí ({SESTRA})")
k, z = schval()
rekni(f"→ schválený plán má {len(k['vety'])} vět; zápis do IRIS na pozadí: {souhrn(z)}")
cp = careplan()
rekni(f"CarePlan/{cp['id']}: {cp['status']}, „{cp['title']}“, autor {cp['author']['display']}, "
      f"{len(cp['activity'])} aktivit, odkazy na {len(cp.get('supportingInfo', []))} zdroje karty")
for a in cp["activity"][:3]:
    rekni(f"  · {a['detail']['description']}")

krok(5, "Pacientka na tabletu: „Je mi špatně“")
kod, _ = api(f"/pacienti/{PACIENT}/parovaci-kod", "POST", {"kdo": "demo"})
_, hl = api("/pacient/parovani", "POST", {"kod": kod["kod"]})
cookie = hl.get("Set-Cookie", "").split(";")[0]
pred = ted()
up, _ = api("/pacient/upozorneni", "POST", {"typ": "je_mi_zle"}, cookie=cookie)
z = pockej_na_zapis(PACIENT, pred)
_, c = iris("Communication/planno-upoz-" + up["upozorneni"]["id"].replace("-", ""))
rekni(f"tablet spárován kódem {kod['kod']}; zápis do IRIS: {souhrn(z)}",
      f"Communication: {c['status']}, priorita {c['priority']}, „{c['payload'][0]['contentString']}“")
pred = ted()
api(f"/upozorneni/{up['upozorneni']['id']}/vyridit", "POST", {"vyridil": SESTRA})
pockej_na_zapis(PACIENT, pred)
_, c = iris("Communication/planno-upoz-" + up["upozorneni"]["id"].replace("-", ""))
rekni(f"sestra vyřídí → Communication: {c['status']}, {c.get('note', [{}])[0].get('text', '')}")

krok(6, "V nemocničním systému přibude komplikace (nová verze karty v IRIS)")
for r in nis("sample-patients/pacient_005_marie_novotna_komplikace.json"):
    rekni(r.split("/")[-1])
st_u05, _ = iris(f"Task/{KARTA}-U05")
rekni(f"→ původní průběh (např. Task/{KARTA}-U05) v IRIS už není: HTTP {st_u05}")

krok(7, "Sestra klikne „Aktualizovat z NIS“ a posune den na 15:00")
akt, _ = api(f"/pacienti/{PACIENT}/iris/aktualizovat", "POST", {})
rekni(f"→ karta verze {akt['verze']} ({'nová' if akt.get('zmena', True) else 'beze změny'})")
sim, _ = api(f"/pacienti/{PACIENT}/sim-cas", "PUT", {"sim_cas": "2026-11-23T15:00:00+01:00", "kdo": "demo"})
rekni(f"→ přepočet plánu v 15:00: {sim['prepocet']['vysledek']}, {sim['prepocet']['zmen']} změn")
k, z = schval()
rekni(f"→ sestra schválí nový plán; zápis do IRIS: {souhrn(z)}")
cp = careplan()
for a in cp["activity"][:3]:
    rekni(f"  · {a['detail']['description']}")
_, h = iris(f"CarePlan/{KARTA}-plan/_history")
verze = []
for e in h.get("entry", []):  # newest first; an earlier demo run ends in a DELETE (no resource)
    if "resource" not in e:
        break
    verze.append(e["resource"]["meta"]["versionId"])
rekni(f"CarePlan/{KARTA}-plan/_history: {len(verze)} verze od začátku dema (plán před komplikací i po ní)")

krok(8, "Kde se na to podívat")
_, pv = iris(f"Provenance?_count=200")
rekni(f"Provenance v IRIS: {len(pv.get('entry', []))} (kdo co kdy zapsal)",
      "",
      f"Swagger UI:        http://localhost:52773/fhir/swagger-ui/index.html  (uživatel {USER}, heslo {'z IRIS_PASSWORD' if os.environ.get('IRIS_PASSWORD') else 'SYS'})",
      "Management Portal: http://localhost:52773/csp/sys/UtilHome.csp → Health → FHIRSERVER",
      f"CarePlan:          {FHIR}/CarePlan/{KARTA}-plan/_history",
      f"Komunikace:        {FHIR}/Communication?subject=Patient/{KARTA}",
      f"Vše o pacientce:   {FHIR}/Patient/{KARTA}/$everything")
