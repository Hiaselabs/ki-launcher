"""Test der PC-Fassung mit allem, was echt ist: llama.cpp von GitHub laden, ein kleines Modell von Hugging Face
laden, starten, chatten, beenden. Aufruf: python tools/pc-test.py <Programm>. Läuft auf Windows, Mac und Linux."""
import json, os, shutil, subprocess, sys, tempfile, time, urllib.request

sys.stdout.reconfigure(encoding="utf-8")
prog, port = os.path.abspath(sys.argv[1]), 7823
data = os.path.join(tempfile.gettempdir(), "kiz-test")
shutil.rmtree(data, ignore_errors=True)
cat = json.load(open(os.path.join(os.path.dirname(__file__), "..", "catalog", "models.json"), encoding="utf-8"))
m = next(x for x in cat["local"] if x["id"] == "qwen3-06b")
q = m["quants"][0]
out = open(os.path.join(tempfile.gettempdir(), "kiz-pc.txt"), "w+", encoding="utf-8", errors="replace")


def api(path, body=None, timeout=20, raw=False):
    r = urllib.request.Request(f"http://127.0.0.1:{port}{path}", json.dumps(body).encode() if body is not None else None,
                               {"X-KIZ": "1", "Content-Type": "application/json"})
    with urllib.request.urlopen(r, timeout=timeout) as x:
        return json.load(x)


p = subprocess.Popen([prog, "--no-browser", "--port", str(port), "--data", data], stdout=out, stderr=subprocess.STDOUT)
bad = []
try:
    for _ in range(40):
        try:
            hw = api("/api/status")["hw"]
            break
        except Exception:
            time.sleep(0.5)
    print("Hardware:", json.dumps(hw, ensure_ascii=False)[:600])
    api("/api/model/start", dict(repo=q["repo"], tag=q["tag"], alias=m["id"], label=m["name"], modelId=m["id"], ctx=4096,
                                 expectGB=q["diskGB"], needGB=1.2, estGen=20, estPp=100, hw="test"))
    seen, t0, last = [], time.time(), 0
    while time.time() - t0 < 600:
        s = api("/api/status")
        st = s["server"]
        if not seen or seen[-1] != st["phase"] or time.time() - last > 15:
            last = time.time()
            print(f"{time.time()-t0:6.1f} s  {st['phase']:12} llama.cpp {st.get('runtimePct', 0):.0f} %  {st['doneGB']:.2f}/{st['totalGB']:.2f} GB  "
                  f"{st['mbps']:.0f} MB/s  RAM {st['memGB']:.2f} GB")
            if not seen or seen[-1] != st["phase"]:
                seen.append(st["phase"])
        if st["phase"] in ("ready", "error"):
            break
        time.sleep(0.5)
    print("Laufzeit:", s["runtime"])
    print("Aufruf:", " ".join(st.get("args") or []))
    if st["phase"] != "ready":
        bad.append(f"Modell nicht bereit: {st['phase']}, {st.get('error')}")
        print("\n".join(st["log"][-25:]))
    else:
        if "downloading" not in seen:
            bad.append("Download nie angezeigt")
        if st["memGB"] <= 0.05:
            bad.append("RAM des Modells nicht gemessen")
        r = api("/v1/chat/completions", dict(model=m["id"], max_tokens=200, temperature=0, chat_template_kwargs={"enable_thinking": False},
                                             messages=[dict(role="user", content="Nenne die Hauptstadt von Bayern. Nur ein Wort.")]), 180)
        text = r["choices"][0]["message"]["content"].strip()
        print("Antwort:", text[:200])
        if not text:
            bad.append("leere Antwort")
        for _ in range(60):
            b = api("/api/status")["server"].get("bench")
            if b:
                break
            time.sleep(1)
        print("Messung:", b)
    api("/api/model/stop", {})
except Exception as e:
    bad.append(f"{type(e).__name__}: {e}")
finally:
    p.terminate()
    try:
        p.wait(15)
    except Exception:
        p.kill()
    out.seek(0)
    print("Ausgabe des Programms:\n" + out.read()[-1500:])
print("FEHLER  " + "; ".join(bad) if bad else "OK      llama.cpp geladen, Modell geladen, Chat antwortet")
sys.exit(bool(bad))
