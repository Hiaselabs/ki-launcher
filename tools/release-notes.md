Die KI-Zentrale findet das beste lokale KI-Modell für deine Hardware, lädt es mit einem Klick und startet einen Coding-Agent dazu.

**Welche Datei?**

| Gerät | Datei |
|---|---|
| Windows (Intel, AMD) | `KI-Zentrale.exe` |
| Windows auf ARM | `KI-Zentrale-arm64.exe` |
| Mac mit Apple-Chip | `KI-Zentrale-mac-apple-silicon` |
| Mac mit Intel | `KI-Zentrale-mac-intel` |
| Linux | `KI-Zentrale-linux-x64`, `KI-Zentrale-linux-arm64` |
| Android-Handy | `KI-Zentrale.apk` |
| Nur ansehen, ohne Installation | `KI-Zentrale-Browser.html` |

**Neu: Ladebalken beim Start, Live-Protokoll**

- **Startbildschirm** mit Prozentbalken und den Schritten, die gerade laufen. Hängt etwas, stehen Grund und Auswege gleich darunter.
- **Live-Protokoll** unter „Mehr“: jede Aktion mit Uhrzeit, live, filterbar, zum Teilen. Auch der Lauf vor einem Absturz bleibt lesbar. Chats stehen nie darin.
- **Benachrichtigung mit Ladebalken**, solange ein Modell lädt.
- **Alte App erkannt:** Ist noch die erste KI-Zentrale (1.0.0) installiert, bietet die neue an, sie zu entfernen. Beide heißen gleich und kamen sich in die Quere.

**Neu: aktuelle Modelle, jede Woche frisch**

- **Neu dabei:** Muse Glimmer 1.5 30B (Meta, das schlauste für zu Hause), Mistral 5 Nano Preview, MiniCPM5 15B (schnell und schlau für normale PCs), Granite 4.2 in 3B und 8B, LFM2.5 8B-A1B und Nemotron 3.5 Bolt E4B fürs Handy. Muse und MiniCPM5 gibt es auch unzensiert.
- **„Mehr“, „Neue Modelle“:** zeigt, was neu ist und ob es auf dein Gerät passt. Dazu prüft die App FrontierWatch auf neue offene Modelle.
- **Die Liste kommt ohne App-Update:** beim Start, alle sechs Stunden und auf Knopfdruck.
- **Geschätzte Bewertungen** kleiner Modelle sind an gemessenen Werten neu ausgerichtet.

**Behoben: Am PC ließ sich llama.cpp nicht laden**

- „Keine passende llama.cpp-Fassung für windows/amd64 gefunden“ kam bei jedem Start. llama.cpp legt seine Programme seit August 2026 an einer anderen Stelle ab, die App findet sie jetzt wieder. Das galt auch für Mac und Linux.
- Jede Version wird vor der Veröffentlichung auf Windows und Linux wirklich ausprobiert: llama.cpp laden, Modell laden, chatten.
- Füllt das schlauste Modell den Speicher fast ganz, empfiehlt die App am PC die fast gleich schlaue Variante mit etwas Luft.

**Behoben: Absturz beim Laden großer Modelle am Handy**

- **Ursache:** llama.cpp hielt das Modell beim Laden doppelt im RAM. Für das 9B wären das rund 11 GB gewesen. Der Speicherwächter von Xiaomi hat dann die App beendet und kann dabei auch andere mitreißen. Jetzt liegt jedes Modell nur noch einmal im RAM.
- **Notbremse:** Wird der RAM knapp, stoppt die App das Modell selbst und sagt warum.
- **Nachfrage vorher:** Sind gerade zu wenig GB frei, fragt die App und schlägt ein passendes Modell vor.
- **Ehrlichere Schätzungen:** Das Tempo richtet sich nach dem gemessenen Modell, das am ähnlichsten groß ist. Vorher zog ein sehr kleines Modell alle Werte nach oben. Der nutzbare RAM am Handy ist vorsichtiger angesetzt.

**Behoben: „In den RAM laden“ stand zu früh da**

- llama.cpp meldet schon vor dem Herunterladen „noch nicht bereit“. Die App hielt das für das Laden in den RAM, zeigte „Herunterladen fertig“ und blieb scheinbar bei 0,0 GB hängen. Jetzt läuft der erste Balken bis zum Ende durch, erst dann kommt der zweite.
- Das Neuverbinden bei hängendem Download greift dadurch jetzt auch wirklich.

**Chat wieder ganz sichtbar, Berechtigungen erklärt**

- **Behoben:** Lag ein Update bereit, rutschte im Chat das Eingabefeld aus dem Bild. Der Hinweis steht jetzt ganz unten unter „Modelle“ und „Mehr“, ein Punkt an „Mehr“ zeigt ihn an.
- **Update auf zwei Wegen:** „APK herunterladen“ geht ohne besondere Erlaubnis. „In der App aktualisieren“ erklärt vorher, welche Erlaubnis es braucht, und macht danach von selbst weiter.
- **Benachrichtigung:** Die App erklärt einmal, wofür sie da ist, und fragt dann nicht mehr von selbst. Alles Weitere steht unter „Mehr“, „Berechtigungen“.

**Ladebalken und RAM-Anzeige**

- **Zwei Balken.** Erst „Herunterladen“ mit GB, MB/s und Restzeit, dann „In den RAM laden“.
- **RAM oben im Kopf.** Der Balken zeigt, was System und Apps belegen, was das Modell belegt und wie viel es noch braucht.
- **Behoben: Download als „Lädt in den Speicher“ angezeigt.** Dazu kam die falsche Warnung, der RAM sei knapp, und ein abgebrochener Download galt als Absturz des Modells.
- **Hängende Downloads.** Kommen eine Minute lang keine Daten an, verbindet die App neu und lädt an derselben Stelle weiter.

**In 1.3**

- **Startet wieder nach einem Hänger.** Blieb beim Laden eines Modells ein alter Prozess hängen, kam die Android-App nicht mehr hoch. Sie räumt jetzt vor jedem Start auf. Klappt der Start trotzdem nicht, zeigt sie den Grund, einen Bericht und Auswege: neu versuchen, sicher starten, Modelle löschen.
- **Mehr und bessere Modelle auf dem Handy.** Die App hat vom RAM zu viel abgezogen. Mit 12 GB RAM laufen jetzt auch Modelle mit 8 und 9 Milliarden Parametern. Bei jedem Modell stehen Speicherbedarf, erwartetes Tempo und eine ehrliche Einschätzung.
- **Neuer Chat.** Gespeicherte Chats mit Suche und Löschen, private Chats, die nirgends gespeichert werden, Fotos und Textdateien, Antworten stoppen, bearbeiten und neu erzeugen, Stil und eigene Anweisung.
- **WLAN-Prüfung.** Über mobile Daten fragt die Android-App vor dem Laden nach oder wartet auf WLAN. Bricht das WLAN beim Laden weg, hält sie an.
- **Speicher und Diagnose** unter „Mehr“: Modelle löschen, angefangene Downloads aufräumen, und eine Übersicht, die auf einen Screenshot passt.

**In 1.2.17: einfacher und viel mehr Modelle.** Statt sieben Bereichen gibt es vier: Modelle, Chat, Agent und Mehr. Ganz oben schaltest du zwischen „Normal“, „Unzensiert“ und „Alle“ um; Empfehlung, Liste und Suche zeigen dann nur diese Sorte. 58 geprüfte Modelle ab 0,3 GB sind dabei, 27 davon unzensiert, die meisten klein genug fürs Handy. Darunter sucht die App auf Hugging Face nach weiteren, die auf dein Gerät passen.

**Neu in 1.2:** kleine Modelle fürs Handy (Qwen3.5 0.8B und 2B, LFM2.5 1.2B, Gemma 4 E2B). Auf Android rechnet die App mit dem RAM, den Android für eine App freimacht, statt nur mit dem gerade freien. Kopplungscodes gelten nur noch zehn Minuten und für ein Gerät, gekoppelte Geräte lassen sich einzeln abmelden, und es gibt einen Offline-Modus ohne automatische Verbindungen. Die Android-App heißt jetzt io.github.hiaselabs.kizentrale: Die alte Fassung einmal deinstallieren, dann die neue installieren.

**Offline-Wikipedia.** Unter „Wissen“ wählst du Deutsch oder Englisch, mit Bildern (Deutsch etwa 50 GB), ohne Bilder (etwa 19 GB) oder nur die Einleitungen (etwa 5 GB). Die App zeigt vorher, wie viel Speicher frei ist und was danach übrig bleibt. Der Download lässt sich anhalten und setzt nach Abbrüchen fort. Im Chat kann das Modell dann in der Wikipedia nachschlagen und nennt die Artikel, die es gelesen hat. Die Pakete und das Leseprogramm kiwix-serve kommen von Kiwix.

**Windows:** Doppelklick. Beim ersten Start meldet Windows eventuell „Der Computer wurde durch Windows geschützt“, weil das Programm nicht signiert ist: „Weitere Informationen“, dann „Trotzdem ausführen“. Unter „Modelle“ auf „Laden und starten“ klicken. Danach startet das beste geladene Modell bei jedem Start von selbst.

**Mac und Linux:** Datei ausführbar machen (`chmod +x`) und starten. Auf dem Mac beim ersten Mal per Rechtsklick „Öffnen“.

**Android:** APK öffnen und Installation aus dieser Quelle erlauben. Die App rechnet entweder selbst auf dem Handy oder nutzt einen PC im WLAN: Am PC unter „Mehr“, „Handy und PC verbinden“ die Freigabe im Heimnetz einschalten, die App findet den PC dann von selbst. Beim ersten Verbinden den Code eingeben, der am PC steht.

Der Signierschlüssel liegt nicht mehr im Repository, sondern verschlüsselt beim Build. **Seit Dezember 2026 gibt es einen neuen Schlüssel:** Wer die App vorher installiert hat, deinstalliert sie einmal und installiert diese Version neu. Danach klappen Updates wieder über die installierte App. Prüfsummen stehen in `SHA256SUMS.txt`, die Herkunft lässt sich mit `gh attestation verify <Datei> -R Hiaselabs/ki-launcher` prüfen.

Passt über installierte Apps mit Schlüssel (SHA-256): fee033da41959bd8ce0eafc4f5027dba9862afa961740d336a462cbf409330a5
