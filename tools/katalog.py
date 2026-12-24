"""Pflege von catalog/models.json.

  python3 tools/katalog.py pruefen                 prüft alle Einträge, auch gegen den letzten Commit
  python3 tools/katalog.py frontier <modelle.json> übernimmt den Stand von FrontierWatch als Kurzliste
  python3 tools/katalog.py offen <modelle.json>    zeigt offene Modelle aus FrontierWatch, die in der Liste fehlen
"""
import datetime, json, os, re, subprocess, sys

ROOT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..")
PFAD = os.path.join(ROOT, "catalog", "models.json")
norm = lambda s: re.sub(r"[^a-z0-9]", "", s.lower())
FELDER = ["id", "name", "maker", "released", "license", "arch", "totalB", "activeB", "kvMBperK", "outFactor",
          "aaTokens", "index", "indexEstimated", "tags", "summary", "source", "quants"]


def lade():
    return json.load(open(PFAD, encoding="utf-8"))


def speichere(c):
    """Eine Zeile je Modell, damit Änderungen im Verlauf lesbar bleiben."""
    d = lambda x: json.dumps(x, ensure_ascii=False)
    teile = []
    for k, v in c.items():
        if isinstance(v, list) and v and isinstance(v[0], dict):
            teile.append(f" {d(k)}: [\n  " + ",\n  ".join(d(x) for x in v) + "\n ]")
        else:
            teile.append(f" {d(k)}: {d(v)}")
    open(PFAD, "w", encoding="utf-8").write("{\n" + ",\n".join(teile) + "\n}\n")


def pruefen(c):
    f, ids = [], set()
    if not re.fullmatch(r"\d{4}-\d\d-\d\d", c["version"]) or c["version"] > str(datetime.date.today() + datetime.timedelta(1)):
        f.append(f"version {c['version']} ist kein gültiges Datum")
    for liste in ("local", "uncensored"):
        for m in c[liste]:
            n = m.get("id", "?")
            f += [f"{n}: Feld {k} fehlt" for k in FELDER if k not in m]
            if n in ids:
                f.append(f"{n}: ID doppelt")
            ids.add(n)
            if n.startswith("unc-") != (liste == "uncensored"):
                f.append(f"{n}: falsche Liste, unzensierte Modelle beginnen mit unc-")
            if not re.fullmatch(r"\d{4}(-\d\d(-\d\d)?)?", m.get("released", "")):
                f.append(f"{n}: released {m.get('released')}")
            if not 0 < m.get("activeB", 0) <= m.get("totalB", 0) or not 0 <= m.get("index", -1) <= 100:
                f.append(f"{n}: Parameter oder index unplausibel")
            if not re.fullmatch(r"https://huggingface\.co/[\w.-]+/[\w.-]+", m.get("source", "")):
                f.append(f"{n}: source {m.get('source')}")
            if not m.get("quants"):
                f.append(f"{n}: keine Variante")
            for q in m.get("quants", []):
                if not re.fullmatch(r"[\w.-]+/[\w.-]+", q.get("repo", "")) or not re.fullmatch(r"[\w.-]*", q.get("tag", "?!")):
                    f.append(f"{n}: Variante {q}")
                elif not 0 < q.get("ramGB", 0) <= q.get("diskGB", 0) or not 1 < q.get("bpw", 0) <= 17:
                    f.append(f"{n} {q['tag']}: Größen {q.get('ramGB')}/{q.get('diskGB')} GB, {q.get('bpw')} bit")
                elif not 0.55 < q["ramGB"] * 8 / m["totalB"] / q["bpw"] < 1.8:
                    f.append(f"{n} {q['tag']}: {q['ramGB']} GB passen nicht zu {m['totalB']} Mrd. mit {q['bpw']} bit")
            for wort in ("—", "–"):
                if wort in m.get("summary", ""):
                    f.append(f"{n}: Gedankenstrich in summary")
    try:
        alt = json.loads(subprocess.check_output(["git", "-C", ROOT, "show", "HEAD:catalog/models.json"], stderr=subprocess.DEVNULL))
        weg = {m["id"] for l in ("local", "uncensored") for m in alt[l]} - ids
        f += [f"{m['id']}: neues Modell ohne Feld added mit dem heutigen Datum" for l in ("local", "uncensored") for m in c[l]
              if m["id"] not in {x["id"] for x in alt[l]} and not re.fullmatch(r"\d{4}-\d\d-\d\d", m.get("added", ""))]
        if len(weg) > 4:
            f.append(f"{len(weg)} Modelle auf einmal entfernt: {', '.join(sorted(weg))}")
        if c["version"] < alt["version"]:
            f.append("version ist älter als vorher, die Apps übernehmen die Liste dann nicht")
    except (subprocess.CalledProcessError, OSError):
        pass
    return f


def frontier(c, pfad):
    d = json.load(open(pfad, encoding="utf-8"))
    ms = d["modelle"]
    kurz = [m for m in ms if m["offen"] != "nein"][:14] + [m for m in ms if m["offen"] == "nein"][:5]
    c["frontier"] = {"stand": d["stand"], "modelle": [{k: m[k] for k in ("name", "firma", "datum", "offen", "score", "index_v5", "gb_4bit", "geraet", "parameter") if m.get(k) is not None} for m in kurz]}


if __name__ == "__main__":
    was, c = (sys.argv[1:] or ["pruefen"])[0], lade()
    if was == "frontier":
        frontier(c, sys.argv[2])
        speichere(c)
        print("FrontierWatch-Stand", c["frontier"]["stand"], "übernommen")
    elif was == "offen":
        da = [norm(m["name"]) for m in c["local"]]
        for m in json.load(open(sys.argv[2], encoding="utf-8"))["modelle"]:
            if m["offen"] != "nein" and not any(x.startswith(norm(m["name"])) for x in da):
                print(m["datum"], m["name"], "|", m["firma"], "|", m.get("gb_4bit", "?"), "GB bei 4 Bit | v5", m.get("index_v5"), "|", m["offen"])
    f = pruefen(c)
    print("\n".join(f) if f else f"OK: {len(c['local'])} normale und {len(c['uncensored'])} unzensierte Modelle, Stand {c['version']}")
    sys.exit(bool(f))
