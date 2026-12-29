package io.github.hiaselabs.kizentrale;

import android.app.Activity;
import android.app.PendingIntent;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.pm.PackageInfo;
import android.content.pm.PackageInstaller;
import android.content.pm.PackageManager;
import android.content.pm.Signature;
import android.net.Uri;
import android.os.Build;
import android.provider.Settings;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.io.PrintWriter;
import java.io.StringWriter;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.text.SimpleDateFormat;
import java.util.Arrays;
import java.util.Date;
import java.util.Locale;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Update in der App, wie im Ladebuch: neueste Version bei GitHub erfragen, APK herunterladen,
 * App, Version und Signatur prüfen und über den Android-Installer einspielen.
 * Es geht nur eine Anfrage an GitHub, ohne Kennung und ohne Daten aus der App.
 */
public final class Updater {

    static final String REPO = "Hiaselabs/ki-launcher";
    static final String ASSET = "KI-Zentrale.apk";
    static final String RELEASES = "https://github.com/" + REPO + "/releases/latest";
    private static final String APP = "KI-Zentrale";
    private static final String KEY_HELP = "So geht es: Wichtige Chats kopieren, App deinstallieren, APK im Browser laden und installieren. Modelle lädst du danach neu, einen PC koppelst du neu.";
    private static final String DOWNLOADS = "https://github.com/" + REPO + "/releases/download/";
    private static final String LOG_FILE = "fehler.log";

    /** Zustände: progress, confirm, permission, denied, done, error. Wird im UI-Thread aufgerufen. */
    public interface Listener {
        void onUpdate(String state, String msg);
    }

    /** version ist null, wenn es nichts Neueres gibt oder die Prüfung nicht ging (Grund in msg). */
    public interface CheckListener {
        void onChecked(String version, String url, String msg);
    }

    private final Activity activity;
    private final Listener listener;
    private final String installAction;
    private BroadcastReceiver receiver;
    private volatile boolean updating;
    /** Adresse, mit der es weitergeht, sobald die Erlaubnis da ist. */
    private String waiting;

    public Updater(Activity activity, Listener listener) {
        this.activity = activity;
        this.listener = listener;
        this.installAction = activity.getPackageName() + ".INSTALL_STATUS";
    }

    // ---------------------------------------------------------------- Anmelden und abmelden

    public void register() {
        receiver = new BroadcastReceiver() {
            @Override
            public void onReceive(Context c, Intent i) {
                onInstallStatus(i);
            }
        };
        IntentFilter f = new IntentFilter(installAction);
        if (Build.VERSION.SDK_INT >= 33) {
            activity.registerReceiver(receiver, f, Context.RECEIVER_NOT_EXPORTED);
        } else {
            activity.registerReceiver(receiver, f);
        }
    }

    public void unregister() {
        if (receiver == null) return;
        try { activity.unregisterReceiver(receiver); } catch (Exception ignored) { }
        receiver = null;
    }

    // ---------------------------------------------------------------- Version

    public String version() {
        try {
            return activity.getPackageManager().getPackageInfo(activity.getPackageName(), 0).versionName;
        } catch (Exception e) {
            return "?";
        }
    }

    /** 1.0.12 ist neuer als 1.0.9 – Zahl für Zahl verglichen. */
    static boolean newer(String a, String b) {
        String[] x = a.split("\\."), y = b.split("\\.");
        for (int i = 0; i < Math.max(x.length, y.length); i++) {
            int d = part(x, i) - part(y, i);
            if (d != 0) return d > 0;
        }
        return false;
    }

    private static int part(String[] p, int i) {
        if (i >= p.length) return 0;
        try { return Integer.parseInt(p[i].replaceAll("\\D.*$", "")); } catch (NumberFormatException e) { return 0; }
    }

    /** Fragt GitHub nach dem neuesten Release. Ergebnis kommt im UI-Thread. */
    public void check(CheckListener l) {
        new Thread(() -> {
            String version = null, url = null, msg;
            HttpURLConnection c = null;
            try {
                c = (HttpURLConnection) new URL("https://api.github.com/repos/" + REPO + "/releases/latest").openConnection();
                c.setRequestProperty("Accept", "application/vnd.github+json");
                c.setConnectTimeout(10000);
                c.setReadTimeout(15000);
                int code = c.getResponseCode();
                if (code == 404) {
                    msg = "Bei GitHub ist kein öffentliches Release zu finden.";
                } else if (code == 403 || code == 429) {
                    msg = "GitHub nimmt gerade keine Anfragen mehr an. Bitte später nochmal versuchen.";
                } else if (code != 200) {
                    msg = "GitHub antwortet mit HTTP " + code + ".";
                } else {
                    JSONObject j = new JSONObject(readAll(c.getInputStream()));
                    String tag = j.optString("tag_name").replaceFirst("^v", "");
                    String mine = version();
                    if (tag.matches("[\\d.]+") && newer(tag, mine)) {
                        version = tag;
                        JSONArray assets = j.optJSONArray("assets");
                        for (int i = 0; assets != null && i < assets.length(); i++) {
                            JSONObject a = assets.getJSONObject(i);
                            if (ASSET.equals(a.optString("name"))) url = a.optString("browser_download_url");
                        }
                        String warn = updateWarning(j.optString("body"), tag);
                        msg = warn.isEmpty() ? "Version " + tag + " ist da (du hast " + mine + "). Deine Daten bleiben erhalten." : warn;
                    } else {
                        msg = "Du hast die neueste Version (" + mine + ").";
                    }
                }
            } catch (Exception e) {
                msg = "Keine Verbindung zu GitHub.";
            } finally {
                if (c != null) c.disconnect();
            }
            final String v = version, u = url, m = msg;
            activity.runOnUiThread(() -> l.onChecked(v, u, m));
        }, "update-check").start();
    }

    private static String readAll(InputStream in) throws Exception {
        try (InputStream s = in) {
            ByteArrayOutputStream out = new ByteArrayOutputStream();
            byte[] buf = new byte[8 * 1024];
            int n;
            while ((n = s.read(buf)) > 0) out.write(buf, 0, n);
            return new String(out.toByteArray(), StandardCharsets.UTF_8);
        }
    }

    // ---------------------------------------------------------------- Passt das Update über die installierte App?

    private static final Pattern SCHLUESSEL = Pattern.compile("Schlüssel \\(SHA-256\\):([^\\n]*[0-9a-f]{64}[^\\n]*)");

    /**
     * Im Release-Text stehen die Schlüssel, über deren Apps sich das Update installieren lässt.
     * Ohne diese Angabe gilt es erst einmal als passend, die Prüfung nach dem Download entscheidet dann.
     */
    static boolean fits(String notes, String mine) {
        Matcher m = SCHLUESSEL.matcher(notes == null ? "" : notes);
        return mine.isEmpty() || !m.find() || m.group(1).contains(mine);
    }

    /**
     * "" oder ein Hinweis, dass der Release-Text einen anderen Schlüssel nennt. Der Text ist kein Beweis: Zum Deinstallieren
     * rät die App erst, wenn die heruntergeladene Datei wirklich anders signiert ist (verify).
     */
    public String updateWarning(String notes, String version) {
        return fits(notes, fingerprint()) ? "" : hint(version);
    }

    static String hint(String version) {
        return "Version " + version + " ist da. Laut Beschreibung hat sie einen neuen Schlüssel. Ob das stimmt, prüft die App nach dem Laden. Bitte noch nichts löschen.";
    }

    static String conflict(String version) {
        return "Version " + version + " ist wirklich mit einem anderen Schlüssel signiert und lässt sich nicht darüber installieren. An deiner App hat sich nichts geändert. Kommt das unerwartet, lies erst auf GitHub nach, bevor du etwas löschst. " + KEY_HELP;
    }

    @SuppressWarnings("deprecation")
    private String fingerprint() {
        try {
            int flags = Build.VERSION.SDK_INT >= 28 ? PackageManager.GET_SIGNING_CERTIFICATES : PackageManager.GET_SIGNATURES;
            byte[] cert = signers(activity.getPackageManager().getPackageInfo(activity.getPackageName(), flags))[0].toByteArray();
            StringBuilder s = new StringBuilder();
            for (byte b : MessageDigest.getInstance("SHA-256").digest(cert)) s.append(String.format("%02x", b));
            return s.toString();
        } catch (Exception e) {
            return "";
        }
    }

    // ---------------------------------------------------------------- Installieren

    public boolean mayInstall() {
        return Build.VERSION.SDK_INT < 26 || activity.getPackageManager().canRequestPackageInstalls();
    }

    /** Öffnet die Android-Seite, auf der man der App das Installieren von Apps erlaubt. */
    public void askInstall() {
        try {
            activity.startActivity(new Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                    Uri.parse("package:" + activity.getPackageName())));
        } catch (Exception e) {
            log("Einstellung „Unbekannte Apps“ nicht gefunden: " + e);
        }
    }

    /** Zurück aus den Einstellungen: mit der Erlaubnis geht das wartende Update weiter. */
    public void resume() {
        String u = waiting;
        if (u == null) return;
        if (mayInstall()) installUpdate(u);
        else {
            waiting = null;
            status("denied", "Ohne die Erlaubnis kann die App sich nicht selbst aktualisieren. „APK herunterladen“ geht trotzdem.");
        }
    }

    public void installUpdate(String url) {
        if (updating) { status("error", "Ein Update läuft schon."); return; }
        if (url == null || url.contains("..") || !url.regionMatches(true, 0, DOWNLOADS, 0, DOWNLOADS.length())) {
            status("error", "Ungültige Update-Adresse.");
            return;
        }
        if (!mayInstall()) {
            waiting = url;
            status("permission", "Schalte in den Android-Einstellungen „Dieser Quelle vertrauen“ für die " + APP + " ein und geh zurück. Dann geht das Update von selbst weiter.");
            activity.runOnUiThread(this::askInstall);
            return;
        }
        waiting = null;
        updating = true;
        new Thread(() -> {
            File apk = new File(activity.getCacheDir(), "update.apk");
            try {
                download(url, apk);
                status("progress", "Prüfe die neue Version …");
                verify(apk);
                status("progress", "Installiere …");
                install(apk);
            } catch (Exception e) {
                updating = false;
                status("error", e.getMessage() != null ? e.getMessage() : e.toString());
            } finally {
                apk.delete();
            }
        }, "update").start();
    }

    private void download(String url, File target) throws Exception {
        HttpURLConnection c = null;
        for (int hop = 0; ; hop++) { // GitHub leitet auf einen Download-Server um
            if (hop > 5) throw new Exception("Download zu oft umgeleitet.");
            c = (HttpURLConnection) new URL(url).openConnection();
            c.setInstanceFollowRedirects(false);
            c.setConnectTimeout(15000);
            c.setReadTimeout(30000);
            int code;
            try {
                code = c.getResponseCode();
            } catch (java.io.IOException e) {
                throw new Exception("Download fehlgeschlagen: keine Verbindung zu GitHub.");
            }
            if (code >= 300 && code < 400) {
                String next = c.getHeaderField("Location");
                c.disconnect();
                if (next == null || !next.startsWith("https://")) throw new Exception("Download umgeleitet auf ungültige Adresse.");
                url = next;
                continue;
            }
            if (code != 200) throw new Exception("Download fehlgeschlagen: HTTP " + code + ".");
            break;
        }
        long total = c.getContentLengthLong(), got = 0;
        int lastPct = -1;
        try (InputStream in = c.getInputStream(); OutputStream out = new FileOutputStream(target)) {
            byte[] buf = new byte[32 * 1024];
            int n;
            while ((n = in.read(buf)) > 0) {
                out.write(buf, 0, n);
                got += n;
                if (total > 0) {
                    int pct = (int) (got * 100 / total) / 5 * 5;
                    if (pct != lastPct) { lastPct = pct; status("progress", "Lade herunter … " + pct + " %"); }
                }
            }
        } finally {
            c.disconnect();
        }
        if (total > 0 && got != total) throw new Exception("Download unvollständig (" + got + " von " + total + " Bytes). Bitte nochmal versuchen.");
    }

    @SuppressWarnings("deprecation")
    private void verify(File apk) throws Exception {
        PackageManager pm = activity.getPackageManager();
        String me = activity.getPackageName();
        int flags = Build.VERSION.SDK_INT >= 28 ? PackageManager.GET_SIGNING_CERTIFICATES : PackageManager.GET_SIGNATURES;
        PackageInfo neu = pm.getPackageArchiveInfo(apk.getPath(), flags);
        if (neu == null) throw new Exception("Die heruntergeladene Datei ist keine gültige APK.");
        PackageInfo alt = pm.getPackageInfo(me, flags);
        if (!me.equals(neu.packageName)) throw new Exception("Falsche App im Update: " + neu.packageName);
        if (code(neu) <= code(alt)) {
            throw new Exception("Du hast schon die neueste Version (" + alt.versionName + ").");
        }
        if (!sameKey(neu, alt)) {
            throw new Exception(conflict(neu.versionName));
        }
    }

    @SuppressWarnings("deprecation")
    private static long code(PackageInfo p) {
        return Build.VERSION.SDK_INT >= 28 ? p.getLongVersionCode() : p.versionCode;
    }

    /** Gleicher Schlüssel, oder ein neuer, den der bisherige nachweislich abgelöst hat (Schlüsselwechsel ab Android 9). */
    private static boolean sameKey(PackageInfo neu, PackageInfo alt) {
        Signature[] a = signers(alt), n = signers(neu);
        if (a == null || n == null || a.length == 0 || n.length == 0) return false;
        if (Arrays.equals(a[0].toByteArray(), n[0].toByteArray())) return true;
        if (Build.VERSION.SDK_INT >= 28 && neu.signingInfo != null && !neu.signingInfo.hasMultipleSigners()) {
            Signature[] past = neu.signingInfo.getSigningCertificateHistory();
            if (past != null) for (Signature s : past) if (Arrays.equals(s.toByteArray(), a[0].toByteArray())) return true;
        }
        return false;
    }

    @SuppressWarnings("deprecation")
    private static Signature[] signers(PackageInfo p) {
        if (Build.VERSION.SDK_INT >= 28 && p.signingInfo != null) return p.signingInfo.getApkContentsSigners();
        return p.signatures;
    }

    private void install(File apk) throws Exception {
        PackageInstaller pi = activity.getPackageManager().getPackageInstaller();
        PackageInstaller.SessionParams params = new PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL);
        params.setAppPackageName(activity.getPackageName());
        params.setSize(apk.length());
        int id = pi.createSession(params);
        try (PackageInstaller.Session session = pi.openSession(id)) {
            try (InputStream in = new FileInputStream(apk); OutputStream out = session.openWrite("update.apk", 0, apk.length())) {
                byte[] buf = new byte[64 * 1024];
                int n;
                while ((n = in.read(buf)) > 0) out.write(buf, 0, n);
                session.fsync(out);
            }
            Intent cb = new Intent(installAction).setPackage(activity.getPackageName());
            int pf = PendingIntent.FLAG_UPDATE_CURRENT | (Build.VERSION.SDK_INT >= 31 ? PendingIntent.FLAG_MUTABLE : 0);
            PendingIntent pending = PendingIntent.getBroadcast(activity, id, cb, pf);
            session.commit(pending.getIntentSender());
        }
    }

    @SuppressWarnings("deprecation")
    private void onInstallStatus(Intent i) {
        int code = i.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE);
        String text = i.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE);
        if (code == PackageInstaller.STATUS_PENDING_USER_ACTION) {
            Intent confirm = i.getParcelableExtra(Intent.EXTRA_INTENT);
            if (confirm == null) {
                updating = false;
                status("error", "Android hat keinen Installationsdialog geliefert.");
                return;
            }
            confirm.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
            try {
                activity.startActivity(confirm);
                status("confirm", "Bitte im Android-Dialog auf „Aktualisieren“ tippen.");
            } catch (Exception e) {
                updating = false;
                status("error", "Android-Dialog ließ sich nicht öffnen: " + e);
            }
            return;
        }
        updating = false;
        if (code == PackageInstaller.STATUS_SUCCESS) status("done", "Update installiert.");
        else status("error", installError(code, text));
    }

    private static String installError(int code, String text) {
        String why;
        switch (code) {
            case PackageInstaller.STATUS_FAILURE_ABORTED: why = "Abgebrochen."; break;
            case PackageInstaller.STATUS_FAILURE_BLOCKED: why = "Von Android oder Play Protect blockiert."; break;
            case PackageInstaller.STATUS_FAILURE_CONFLICT: why = "Passt nicht zur installierten App (anderer Schlüssel?)."; break;
            case PackageInstaller.STATUS_FAILURE_INCOMPATIBLE: why = "Nicht mit diesem Handy kompatibel."; break;
            case PackageInstaller.STATUS_FAILURE_INVALID: why = "Die Datei ist beschädigt oder unvollständig."; break;
            case PackageInstaller.STATUS_FAILURE_STORAGE: why = "Zu wenig Speicherplatz."; break;
            default: why = "Installation fehlgeschlagen.";
        }
        return why + (text != null && !text.isEmpty() ? " (" + text + ")" : "") + " Code " + code;
    }

    private void status(String state, String msg) {
        if (!"progress".equals(state)) log("Update " + state + ": " + msg);
        activity.runOnUiThread(() -> listener.onUpdate(state, msg));
    }

    // ---------------------------------------------------------------- Fehlerprotokoll (bleibt auf dem Handy)

    /** Schreibt Abstürze ins Protokoll und gibt sie danach an Android weiter. */
    public void logCrashes() {
        Thread.UncaughtExceptionHandler prev = Thread.getDefaultUncaughtExceptionHandler();
        Thread.setDefaultUncaughtExceptionHandler((t, e) -> {
            StringWriter sw = new StringWriter();
            e.printStackTrace(new PrintWriter(sw));
            log("Absturz: " + sw);
            if (prev != null) prev.uncaughtException(t, e);
        });
    }

    public synchronized void log(String msg) {
        try {
            File f = new File(activity.getFilesDir(), LOG_FILE);
            if (f.length() > 64 * 1024) f.delete(); // nicht endlos wachsen lassen
            String ts = new SimpleDateFormat("yyyy-MM-dd HH:mm:ss", Locale.GERMANY).format(new Date());
            try (FileOutputStream out = new FileOutputStream(f, true)) {
                out.write((ts + " [App " + version() + ", Android " + Build.VERSION.RELEASE + ", "
                        + Build.MANUFACTURER + " " + Build.MODEL + "] " + msg + "\n").getBytes(StandardCharsets.UTF_8));
            }
        } catch (Exception ignored) {
        }
    }

    public String readLog() {
        File f = new File(activity.getFilesDir(), LOG_FILE);
        if (!f.exists()) return "";
        try {
            return readAll(new FileInputStream(f));
        } catch (Exception e) {
            return "";
        }
    }

    public void clearLog() {
        new File(activity.getFilesDir(), LOG_FILE).delete();
    }
}
