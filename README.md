<div align="center">

<img src="logo.svg" width="112" height="112" alt="Logo KI-Zentrale">

# KI-Zentrale

</div>

Findet das beste lokale KI-Modell für die Hardware, die du gerade hast, lädt es mit einem Klick und startet einen eingebauten Coding-Agent dazu. Läuft auf Windows, Mac, Linux und Android, mit Grafikkarten von NVIDIA, AMD, Intel und Apple oder nur mit dem Prozessor.

**Download:** [Releases](https://github.com/Hiaselabs/ki-launcher/releases/latest), dort steht auch, welche Datei für welches Gerät ist.

## Was sie macht

- **Misst bei jedem Start** Prozessor, RAM (gesamt und gerade frei), Grafikkarte und Grafikspeicher. Ist heute weniger RAM frei, empfiehlt sie heute ein anderes Modell.
- **Umschalter „Normal“, „Unzensiert“, „Alle“**: Empfehlung, Liste und Suche zeigen nur die gewählte Sorte. Rund 60 geprüfte Modelle ab 0,3 GB, dazu die Suche auf Hugging Face.
- **Empfiehlt das beste Modell** für das Gerät. Für jedes: geschätzte Tokens pro Sekunde, Intelligenz (Artificial Analysis Index v5), Zeit für typische Aufgaben und Downloadgröße.
- **Ein Klick lädt und startet**: llama.cpp wird automatisch geholt (Vulkan- bzw. Metal-Fassung, herstellerunabhängig), das Modell kommt von Hugging Face. Fortschritt, Restzeit und Fehler auf Deutsch.
- **Misst nach dem Start das echte Tempo** und rechnet alle Schätzungen danach mit deinen Werten.
- **Merkt sich alles** und zeigt beim nächsten Start, was sich geändert hat: mehr oder weniger freier RAM, neue Modelle im Katalog.
- **Vergleich mit Cloud-Modellen** (Claude Opus 5.5, Fable 5.2, GPT-6.2, Gemini 4 und andere): Intelligenz gegen Wartezeit für eine Frage, einen Bugfix, ein Feature.
- **Ein Klick für alles**: Der große Knopf auf der Startseite lädt das empfohlene Modell, startet es und öffnet den Agent. Ab dann startet das beste schon geladene Modell bei jedem Programmstart von selbst. Wird ein besseres Modell empfohlen, als geladen ist, schlägt die KI-Zentrale es vor.
- **Eingebauter Coding-Agent**: liest das Projekt, ändert Dateien (mit Diff-Ansicht und Rückgängig) und führt Tests aus. Dateien ändert er nur im gewählten Ordner. Jeder Befehl braucht deine Freigabe, außer du schaltest das ab. Befehle laufen ab Werk in einem **Schutzraum**, wahlweise im **YOLO-Modus** direkt auf dem Rechner (siehe unten). Umgebungsvariablen, die nach Passwort oder Zugangsschlüssel aussehen, bekommt er nicht. OpenCode, Aider und Continue lassen sich weiterhin anbinden, OpenCode wird auf Wunsch ohne Node.js installiert.
- **Chat** mit gespeicherten und privaten Chats, Suche, Fotos und Textdateien, Stil und eigener Anweisung, auf Wunsch mit Nachschlagen in der Offline-Wikipedia.
- **Diagnose und Speicher**: erklärt die Modellauswahl, hält den letzten Absturz fest, löscht Modelle. Die Android-App prüft vor Downloads, ob WLAN da ist.
- **Offline-Wikipedia** (über Kiwix): Deutsch oder Englisch, mit Bildern, ohne Bilder oder nur Einleitungen. Die App zeigt freien und benötigten Speicher, lädt mit Pause und Fortsetzen und stellt die Wikipedia unter `/wiki/` bereit, auch fürs Handy im WLAN.
- **Android-App**: rechnet selbst auf dem Handy (llama.cpp ist eingebaut) oder findet einen PC im WLAN und nutzt dessen Rechenleistung für Chat und Agent. Jedes Gerät koppelt sich einmal mit dem sechsstelligen Code, der am PC steht; ohne Code ist vom Netz aus nichts erreichbar.

## Neue Modelle ohne Update

Der Modellkatalog liegt in [`catalog/models.json`](catalog/models.json). Das Programm lädt ihn beim Start und alle sechs Stunden von GitHub. Ein neues Modell eintragen, mit `python3 tools/katalog.py pruefen` kontrollieren, pushen, fertig. `tools/katalog.py offen` zeigt, welche offenen Modelle aus FrontierWatch noch fehlen. Zusätzlich zeigt der Reiter „Modelle“ die gerade beliebten GGUF-Modelle von Hugging Face, die noch nicht im Katalog stehen.

## Starten

Programm herunterladen (Releases) und doppelklicken. Unter Windows erscheint beim ersten Start eventuell „Der Computer wurde durch Windows geschützt“: „Weitere Informationen“, dann „Trotzdem ausführen“. Das liegt daran, dass das Programm nicht signiert ist.

Das Konsolenfenster offen lassen. Schließen beendet die KI-Zentrale und das laufende Modell.

Daten (Modelle, llama.cpp, Einstellungen):

- Windows: `%LOCALAPPDATA%\KI-Zentrale`
- Mac: `~/Library/Application Support/KI-Zentrale`
- Linux: `~/.local/share/ki-zentrale`

Optionen: `--port 7777`, `--no-browser`, `--data <Ordner>`.

## Bauen

Go 1.22 oder neuer, keine weiteren Abhängigkeiten.

```
sh tools/build.sh
```

Legt alle Programme und die Browser-Fassung (`dist/index.html`) in `dist/`.

Jeder Push auf main baut auf GitHub alles, auch die APK, und legt ein Release `v1.3.<Build-Nummer>` an (`.github/workflows/release.yml`). Die Android-App fragt beim Start nach dem neuesten Release (nicht im Offline-Modus) und bietet „Jetzt aktualisieren“ an; vorher prüft sie App, Version und Signatur. Die APK enthält das Backend für Android und `llama-server` aus dem offiziellen Android-Paket von llama.cpp. Die Browser-Fassung landet zusätzlich auf GitHub Pages, sobald unter Settings → Pages als Quelle „GitHub Actions“ gewählt ist.

## Aufbau

| Datei | Aufgabe |
|---|---|
| `app/main.go` | Webserver, Schutz gegen fremde Seiten, Heimnetz-Freigabe |
| `app/hw*.go` | Hardware-Erkennung je System, freier Grafikspeicher über llama.cpp |
| `app/runtime.go` | llama.cpp herunterladen und aktuell halten |
| `app/server.go` | Modell starten, Download-Fortschritt, Tempo-Messung, Fehlertexte |
| `app/frontier.go` | Prüft [FrontierWatch](https://github.com/Hiaselabs/frontierwatch) auf neue Modelle |
| `app/ram.go` | Fortschritt beim Herunterladen und beim Laden in den RAM, RAM des laufenden Modells |
| `app/catalog.go` | Katalog von GitHub, Zwischenspeicher |
| `app/discover.go` | Beliebte Modelle von Hugging Face |
| `app/schutzraum*.go` | Schutzraum und YOLO-Modus für Befehle des Agents, je System eine Datei |
| `app/workspace.go` | Werkzeuge des eingebauten Agents: lesen, schreiben, ändern, suchen, Befehle; Rückgängig |
| `app/wiki.go` | Offline-Wikipedia: Kiwix-Katalog, Download mit Fortsetzen, kiwix-serve, Suche und Lesen für den Chat |
| `app/sicher.go` | Downloads nur verschlüsselt, Programme nur mit passender Prüfsumme |
| `app/pair.go` | Kopplung von Handy und anderen Geräten, PC-Suche im WLAN |
| `app/android.go` | Android: DNS, Zertifikate, Handy-Chip |
| `app/harness.go` | OpenCode installieren und im Projektordner starten |
| `android/` | Android-App: Oberfläche und Hintergrund-Dienst |
| `app/web/index.html` | Oberfläche, Schätzungen, Vergleich (läuft auch ohne Programm) |

Schätzungen beruhen auf Speicherbandbreite und Rechenleistung. Sie sind Richtwerte, bis die erste Messung auf deinem Rechner da ist.

Vor jedem Release lädt `tools/pc-test.py` auf Windows und Linux llama.cpp und ein kleines Modell und chattet damit. Klappt das nicht, gibt es kein Release. Auf dem Mac läuft derselbe Test, hält das Release aber nicht auf.

Jeder Push auf main startet zusätzlich den Android-Test im Emulator (`tools/android-test.sh`): eingefrorener alter Dienst, Download, RAM-Messung, Hänger beim Laden, Startfehlerseite. Das Ergebnis samt Bildern liegt danach im Zweig `ci-android`.

## Sicherheit

- **App-Update (Android):** lädt nur aus den eigenen GitHub-Releases über https und prüft vor dem Installieren App, Version und Signatur. Den Dialog zum Installieren zeigt Android.
- **Programme am PC:** llama.cpp wird nur mit der Prüfsumme von GitHub installiert, OpenCode nur mit der Prüfsumme der npm-Registry. Fehlt sie oder passt sie nicht, wird nichts ausgepackt. kiwix-serve wird gegen die Prüfsumme von Kiwix geprüft, sofern der Server eine liefert.
- **Unverschlüsselt (http)** geht nur zum eigenen Gerät und zu privaten Adressen im Heimnetz. Weiterleitungen von https auf http werden nicht befolgt.
- **Schutzraum für Befehle des Agenten:** ab Werk an, einstellbar unter dem Eingabefeld des Agenten.

  | | Schreiben | Andere Dateien lesen | Internet |
  |---|---|---|---|
  | Windows (niedrige Integritätsstufe) | nur im Projektordner | möglich | möglich |
  | Mac (`sandbox-exec`) | nur im Projektordner | Benutzerordner gesperrt | gesperrt, einschaltbar |
  | Linux (`bubblewrap`, muss installiert sein) | nur im Projektordner | nur Programme | gesperrt, einschaltbar |
  | YOLO-Modus, alle Systeme | überall | möglich | möglich |

  Fehlt der Schutzraum auf einem Rechner, laufen keine Befehle, bis er da ist oder du den YOLO-Modus wählst. Umstellen geht nur direkt am PC. Unter Windows markiert die KI-Zentrale den Projektordner dafür als „niedrige Verbindlichkeitsstufe“; am Inhalt ändert das nichts. Programme, die ihre Daten im Benutzerordner ablegen (etwa Gradle oder Docker), brauchen meist den YOLO-Modus. OpenCode im Terminal läuft außerhalb des Schutzraums.
- **Coding-Agent vom Handy aus:** ab Werk aus. Am PC unter „Mehr“, „Handy und PC verbinden“ einschalten, nach jedem Neustart ist er wieder aus. Andere Geräte kommen nur an Ordner, die am PC schon offen waren, und jeden Befehl bestätigst du am PC. Ohne Antwort innerhalb von drei Minuten läuft er nicht.
- Zwischen Handy und PC im WLAN bleibt die Verbindung unverschlüsselt. Nutze die Freigabe deshalb nur im eigenen WLAN.

## Lizenz

Der Code steht unter der [MIT-Lizenz](LICENSE). Die Schriften Inter und Space Grotesk stehen unter der SIL Open Font License (`app/web/lizenzen/`). llama.cpp, Kiwix und die Modelle haben eigene Lizenzen.
