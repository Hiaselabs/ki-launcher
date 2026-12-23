#!/bin/sh
# Baut eine Test-APK für den Emulator (x86_64) aus dem Quellordner $1 nach $2.
set -e
SRC=$1; OUT=$2; HERE=$(cd "$(dirname "$0")" && pwd)
NDK=$(ls -d "$ANDROID_HOME"/ndk/* | sort -V | tail -1)
export CC="$NDK/toolchains/llvm/prebuilt/linux-x86_64/bin/x86_64-linux-android28-clang"
export CGO_ENABLED=1 GOOS=android GOARCH=amd64
J="$SRC/android/app/src/main/jniLibs/x86_64"; mkdir -p "$J"
cp "$SRC/catalog/models.json" "$SRC/app/web/models.json"
(cd "$SRC/app" && go build -o "$J/libkizentrale.so" .)
(cd "$HERE/testmodell" && go build -o "$J/libllamaserver.so" .)
cp "$J/libllamaserver.so" "$J/libkiwixserve.so"
sed -i "s/abiFilters 'arm64-v8a'/abiFilters(System.getenv('KIZ_ABI') ?: 'arm64-v8a')/" "$SRC/android/app/build.gradle"
(cd "$SRC/android" && KIZ_ABI=x86_64 KIZ_VERSION=9.9.9 gradle assembleDebug --no-daemon -q)
cp "$SRC"/android/app/build/outputs/apk/debug/app-debug.apk "$OUT"
