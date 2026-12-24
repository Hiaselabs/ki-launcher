#!/bin/sh
# Baut die KI-Zentrale für alle Systeme und die Browser-Fassung.
# Aufruf aus dem Repo-Ordner: sh tools/build.sh
set -e
cd "$(dirname "$0")/.."
cp catalog/models.json app/web/models.json
mkdir -p dist
cd app
gofmt -l . | (! grep .) || { echo "gofmt meldet Abweichungen"; exit 1; }
go vet ./...
go test -count=1 ./...
[ -z "$(command -v java)" ] || java ../android/app/src/main/java/io/github/hiaselabs/kizentrale/Heimnetz.java
L="-s -w"
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$L" -o ../dist/KI-Zentrale.exe .
GOOS=windows GOARCH=arm64 go build -trimpath -ldflags "$L" -o ../dist/KI-Zentrale-arm64.exe .
GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags "$L" -o ../dist/KI-Zentrale-mac-apple-silicon .
GOOS=darwin  GOARCH=amd64 go build -trimpath -ldflags "$L" -o ../dist/KI-Zentrale-mac-intel .
GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "$L" -o ../dist/KI-Zentrale-linux-x64 .
GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags "$L" -o ../dist/KI-Zentrale-linux-arm64 .
cd ..
# Browser-Fassung: Seite mit eingebautem Katalog
python3 - <<'PY'
cat=open('catalog/models.json',encoding='utf-8').read().replace('</','<\\/')
page=open('app/web/index.html',encoding='utf-8').read().replace('/*CATALOG*/',cat,1)
open('dist/index.html','w',encoding='utf-8').write(page)
PY
ls -la dist
