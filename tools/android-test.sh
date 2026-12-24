#!/bin/bash
# Läuft im Emulator: normaler Start, eingefrorener alter Dienst, Hänger beim Laden, Startfehlerseite.
P=io.github.hiaselabs.kizentrale; O=${OUT:-/tmp/atest}; mkdir -p "$O"; R="$O/ergebnis.txt"; : > "$R"; FAIL=0
say(){ echo "$*" | tee -a "$R"; }
ok(){ if [ "$2" = 1 ]; then say "OK      $1"; else say "FEHLER  $1"; [ -n "$3" ] || FAIL=1; fi; }
ra(){ adb shell "run-as $P sh -c '$*'" 2>/dev/null | tr -d '\r'; }
shot(){ adb exec-out screencap -p > "$O/$1.png"; }
open(){ adb shell am start -W -n $P/.MainActivity >/dev/null 2>&1; }
pids(){ adb shell "run-as $P sh -c 'for d in /proc/[0-9]*; do tr \"\\0\" \" \" < \$d/cmdline 2>/dev/null | grep -q \"$1\" && basename \$d; done'" 2>/dev/null | tr -d '\r'; }
port(){ ra 'cat files/backend.log' | grep -o 'Port [0-9]*,\|127.0.0.1:[0-9]*/' | tail -1 | sed 's/.*[: ]//' | tr -dc 0-9; }
tok(){ ra 'cat shared_prefs/kiz.xml' | grep -o '[0-9a-f]\{48\}' | head -1; }
call(){ # Pfad [Daten]
  PO=$(port); PO=${PO:-7777}; adb forward tcp:17777 tcp:$PO >/dev/null
  if [ -n "$2" ]; then curl -s -m 6 -H "Host: 127.0.0.1:$PO" -H "Cookie: kiz_l=$(tok)" -H 'X-KIZ: 1' -d "$2" "http://127.0.0.1:17777$1"
  else curl -s -m 6 -H "Host: 127.0.0.1:$PO" -H "Cookie: kiz_l=$(tok)" "http://127.0.0.1:17777$1"; fi; }
alive(){ for i in $(seq 1 "${1:-20}"); do call /api/status | grep -q ki-zentrale && { echo 1; return; }; sleep 1; done; echo 0; }
ui(){ adb shell uiautomator dump /sdcard/u.xml >/dev/null 2>&1; adb shell cat /sdcard/u.xml 2>/dev/null; }
fresh(){ adb uninstall $P >/dev/null 2>&1; adb install -r -g "$1" >/dev/null 2>&1; adb shell pm grant $P android.permission.POST_NOTIFICATIONS 2>/dev/null; }
START='{"repo":"test/Modell-GGUF","tag":"Q4_K_M","label":"Testmodell","ctx":4096,"modelId":"x","expectGB":0.1}'

# Alter Dienst mit derselben Kennung hält Port 7777 und antwortet nie mehr (eingefroren)
stuck(){
  adb shell am force-stop $P; sleep 1
  LIB=$(adb shell pm path $P | sed 's/package://;s/base.apk//' | tr -d '\r')lib/x86_64
  ra "mkdir -p files/alt; nohup $LIB/libkizentrale.so --no-browser --port 7777 --data files/alt >/dev/null 2>&1 &"; sleep 3
  Z=$(pids libkizentrale.so | head -1); ra "kill -STOP $Z"; sleep 1
  say "        eingefroren: $Z $(adb shell grep State /proc/$Z/status | tr -d '\r'), Port 7777 belegt: $(adb shell 'cat /proc/net/tcp' | grep -ci ':1E61 00000000')"
  open; ok "$1: startet trotz eingefrorenem altem Dienst" "$(alive 50)" "$2"; sleep 3; shot "$1-eingefroren"
  say "        Protokoll: $(ra 'tail -c 300 files/backend.log' | tr '\n' '|')"
  ra "kill -9 $Z"
}
adb root >/dev/null; sleep 3; adb wait-for-device
adb shell settings put global hide_error_dialogs 1
if [ -f "$ALT" ]; then say "== Bisherige Fassung (nur zum Vergleich)"; fresh "$ALT"; open; ok "alt: erster Start" "$(alive 40)" egal; stuck alt egal; fi
say "== Neue Fassung"; fresh "$NEU"
open; ok "neu: erster Start" "$(alive 40)"; sleep 4; shot neu-start
stuck neu
adb shell am force-stop $P; sleep 1; adb shell am start -n $P/.MainActivity >/dev/null; for i in 1 2 3; do shot "neu-startbild$i"; done; ok "neu: wieder normal" "$(alive 40)"
ra 'cat files/backend.log' > "$O/backend.log"; grep -m1 'Start ' "$O/backend.log" | sed 's/^/        /' | tee -a "$R"
C=$(curl -s -o /dev/null -w '%{http_code}' -H "Host: 127.0.0.1:$(port)" http://127.0.0.1:17777/api/status); ok "ohne Schlüssel kein Zugriff ($C)" "$([ "$C" = 403 ] && echo 1)"
ok "Live-Protokoll läuft mit" "$(call "/api/log?after=0" | grep -q "Dienst läuft auf Port" && echo 1)"
say "        Hardware: $(call /api/hw | head -c 420)"

ra 'mkdir -p files/models; touch files/models/LANGSAM'; call /api/model/start "$START" >/dev/null; sleep 7; X=$(call /api/status)
say "        Download: $(echo "$X" | grep -o '"doneGB":[0-9.]*\|"mbps":[0-9.]*\|"idleSec":[0-9]*' | tr '\n' ' ')"
ok "Download wird als Download angezeigt" "$(echo "$X" | grep -q '"phase":"downloading"' && echo "$X" | grep -q '"doneGB":0\.0[1-9]' && echo 1)"; shot neu-download
N=$(adb shell dumpsys notification --noredact | tr -d '\r' | grep -A60 "pkg=$P" | grep 'android.progress=\|android.text=' | head -4 | tr '\n' ' ')
ok "Benachrichtigung zeigt den Ladebalken ($(echo $N))" "$(echo "$N" | grep -q 'android.progress=.*([1-9]' && echo 1)"
adb shell cmd statusbar expand-notifications; sleep 2; shot neu-benachrichtigung-balken; adb shell cmd statusbar collapse
ra 'rm files/models/LANGSAM'; for i in $(seq 1 25); do call /api/status | grep -q '"phase":"ready"' && break; sleep 1; done
ok "Modell startet" "$(call /api/status | grep -q '"phase":"ready"' && echo 1)"
sleep 2; ok "RAM des Modells gemessen ($(call /api/status | grep -o '"memGB":[0-9.]*'))" "$(call /api/status | grep -q '"memGB":0\.\(0[89]\|1\)' && echo 1)"; shot neu-laeuft
ok "Fotos erkannt" "$(call /api/status | grep -q '"vision":true' && echo 1)"
ok "Chat antwortet" "$(call /v1/chat/completions '{"messages":[]}' | grep -q Servus && echo 1)"
ok "Chat speichern" "$(call /api/chats/save '{"id":"abc123","title":"Test","msgs":[{"r":"user","c":"Hi"}]}' | grep -q true && echo 1)"
say "        Aufruf: $(call /api/status | grep -o '"args":\[[^]]*\]' | head -c 420)"

L=$(pids libllamaserver.so | head -1)
adb shell am start-foreground-service -n $P/.BackendService -a $P.RESTART >/dev/null 2>&1; sleep 4
ok "Dienst neu gestartet" "$(alive 30)"
ok "alter Modellprozess wird dabei beendet ($L)" "$([ -n "$L" ] && ! adb shell "[ -d /proc/$L ]" && echo 1)"

ra 'touch files/models/HAENGT'; call /api/model/start "$START" >/dev/null; sleep 12
say "        Stand: $(call /api/status | grep -o '"phase":"[a-z]*"\|"log":\[[^]]*\]' | tr '\n' ' ' | head -c 300)"
ok "Modell hängt beim Laden" "$(call /api/status | grep -q '"phase":"loading"' && echo 1)"
A=$(adb shell pidof $P | tr -d '\r'); adb shell kill -9 $A; sleep 3; open
ok "Neustart nach Hänger beim Laden" "$(alive 45)"
ok "Absturz wurde bemerkt" "$(call /api/status | grep -q '"crashed":true' && echo 1)"
ok "Chat ist noch da" "$(call /api/chats | grep -q abc123 && echo 1)"
sleep 4; shot neu-absturzhinweis

# Startfehlerseite: jeden Dienst sofort anhalten
cat > /tmp/halt.sh <<'X'
E=$(($(date +%s)+48)); while [ $(date +%s) -lt $E ]; do for p in $(pidof libkizentrale.so); do kill -STOP $p; done; done
X
adb push /tmp/halt.sh /data/local/tmp/halt.sh >/dev/null; adb shell am force-stop $P; sleep 1
adb shell sh /data/local/tmp/halt.sh & S=$!
sleep 1; open; sleep 40; shot neu-startfehler; wait $S
ok "Dienst bleibt dabei stumm, Fehlerseite im Bild neu-startfehler" "$([ "$(alive 2)" = 0 ] && echo 1)"
W=$(adb shell wm size | grep -o '[0-9]*x[0-9]*' | tail -1); adb shell input tap $((${W%x*}/2)) $((${W#*x}*296/1000))
ok "„Neu versuchen“ startet wieder" "$(alive 40)"; sleep 4; shot neu-wieder-da
# Benachrichtigung: einmal erklären, bei „Nicht nötig“ nie wieder von selbst fragen
adb shell pm revoke $P android.permission.POST_NOTIFICATIONS; adb shell am force-stop $P; sleep 1; open; sleep 6; U=$(ui); shot neu-benachrichtigung
ok "Benachrichtigung wird erklärt" "$(echo "$U" | grep -q 'Benachrichtigung erlauben?' && echo 1)"
B=$(echo "$U" | grep -oi 'text="nicht nötig"[^>]*bounds="[^"]*"' | grep -o '\[[0-9]*,[0-9]*\]' | tr -d '[]' | tr '\n' ' '); set -- ${B//,/ }
[ -n "$4" ] && adb shell input tap $((($1+$3)/2)) $((($2+$4)/2)); sleep 2; adb shell am force-stop $P; sleep 1; open; sleep 6
ok "fragt danach nicht noch einmal" "$([ -n "$4" ] && ! ui | grep -q 'Benachrichtigung' && [ "$(alive 20)" = 1 ] && echo 1)"
# Echter Fall: Die Urfassung mit alter Kennung ist daneben installiert
U=de.derschranner.kizentrale
if [ -f "$URALT" ]; then
  say "== Urfassung 1.0.0 daneben"; adb install -r -g "$URALT" 2>&1 | tail -1 | sed 's/^/        /'
  adb shell am start -W -n $U/.MainActivity >/dev/null 2>&1; sleep 25; shot uralt-start
  adb shell am force-stop $P; sleep 1; open; ok "startet auch neben der Urfassung" "$(alive 40)"; sleep 5; T=$(ui); shot neu-alte-app
  ok "Hinweis auf die alte App" "$(echo "$T" | grep -q 'alte KI-Zentrale' && echo 1)"
  B=$(echo "$T" | grep -o 'text="Alte App entfernen"[^>]*bounds="[^"]*"' | head -1 | grep -o '\[[0-9]*,[0-9]*\]' | tr -d '[]' | tr '\n' ' '); set -- ${B//,/ }
  [ -n "$4" ] && adb shell input tap $((($1+$3)/2)) $((($2+$4)/2)); sleep 4; T=$(ui); shot neu-alte-app-frage
  B=$(echo "$T" | grep -o 'text="OK"[^>]*bounds="[^"]*"' | head -1 | grep -o '\[[0-9]*,[0-9]*\]' | tr -d '[]' | tr '\n' ' '); set -- ${B//,/ }
  [ -n "$4" ] && adb shell input tap $((($1+$3)/2)) $((($2+$4)/2)); sleep 6; shot neu-alte-app-weg
  ok "alte App lässt sich aus der neuen entfernen" "$(adb shell pm path $U | grep -q package || echo 1)"
  ok "Hinweis ist danach weg" "$(ui | grep -q 'alte KI-Zentrale' || echo 1)"
fi
adb logcat -d -s AndroidRuntime:E | grep -A25 "Process: $P" | head -40 > "$O/abstuerze.txt"
ok "keine Abstürze der App selbst" "$([ -s "$O/abstuerze.txt" ] || echo 1)"
exit $FAIL
