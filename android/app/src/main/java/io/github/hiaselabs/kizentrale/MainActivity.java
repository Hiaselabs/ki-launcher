package io.github.hiaselabs.kizentrale;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.app.NotificationManager;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.pm.PackageManager;
import android.graphics.Color;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import android.provider.Settings;
import android.view.View;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.webkit.CookieManager;
import android.webkit.JavascriptInterface;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.LinearLayout;

import org.json.JSONObject;

import java.io.ByteArrayInputStream;
import java.io.File;
import java.io.RandomAccessFile;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;

/**
 * Zeigt die Oberfläche der KI-Zentrale. Sie kommt vom Backend auf dem Handy (127.0.0.1)
 * oder, nach dem Verbinden, von einem PC im WLAN.
 */
public class MainActivity extends Activity {
    static final String FINISH = "io.github.hiaselabs.kizentrale.FINISH";
    private static final String OLD_APP = "de.derschranner.kizentrale";
    private static final int PICK = 7, ASK_NOTIFY = 1;
    private long askedAt;

    private static String home() {
        return "http://127.0.0.1:" + BackendService.port + "/";
    }

    /** true, solange die eigene Oberfläche oder die Startseite zu sehen ist, nicht die eines PCs im WLAN. */
    private volatile boolean own = true;
    private android.webkit.ValueCallback<Uri[]> picked;
    private volatile int waitRun;

    private WebView web;
    private View top, bottom, cover;
    private final Handler ui = new Handler(Looper.getMainLooper());
    private boolean loaded;
    private Updater updater;

    private final BroadcastReceiver finish = new BroadcastReceiver() {
        @Override
        public void onReceive(Context c, Intent i) {
            finishAndRemoveTask();
        }
    };

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        updater = new Updater(this, (st, msg) -> {
            if (!isDestroyed()) web.evaluateJavascript("window.kizUpdate && window.kizUpdate("
                    + JSONObject.quote(st) + "," + JSONObject.quote(msg) + ")", null);
        });
        updater.logCrashes();
        updater.register();
        int cobalt = Color.parseColor("#1240e0");
        boolean night = (getResources().getConfiguration().uiMode & android.content.res.Configuration.UI_MODE_NIGHT_MASK) == android.content.res.Configuration.UI_MODE_NIGHT_YES;

        LinearLayout root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        root.setBackgroundColor(night ? Color.parseColor("#0a0d18") : Color.WHITE);
        top = new View(this);
        top.setBackgroundColor(cobalt);
        bottom = new View(this);
        web = new WebView(this);
        root.addView(top, new LinearLayout.LayoutParams(-1, 0));
        android.widget.FrameLayout mid = new android.widget.FrameLayout(this);
        mid.addView(web, new android.widget.FrameLayout.LayoutParams(-1, -1));
        cover = cover(cobalt, night);
        mid.addView(cover, new android.widget.FrameLayout.LayoutParams(-1, -1));
        root.addView(mid, new LinearLayout.LayoutParams(-1, 0, 1f));
        root.addView(bottom, new LinearLayout.LayoutParams(-1, 0));
        setContentView(root);

        // Ab Android 11 zeichnet die App selbst unter Status- und Navigationsleiste (ab Android 15 ist das Pflicht);
        // die Abstände kommen aus den Insets. Darunter regelt Android das wie gewohnt.
        if (Build.VERSION.SDK_INT >= 30) {
            root.setOnApplyWindowInsetsListener((v, ins) -> {
                android.graphics.Insets i = ins.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.ime() | WindowInsets.Type.displayCutout());
                top.getLayoutParams().height = i.top;
                bottom.getLayoutParams().height = i.bottom;
                v.setPadding(i.left, 0, i.right, 0);
                top.requestLayout();
                bottom.requestLayout();
                return WindowInsets.CONSUMED;
            });
            getWindow().setDecorFitsSystemWindows(false);
            WindowInsetsController c = getWindow().getInsetsController();
            if (c != null) c.setSystemBarsAppearance(night ? 0 : WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS,
                    WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS | WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS);
        }
        getWindow().setStatusBarColor(cobalt);
        getWindow().setNavigationBarColor(night ? Color.parseColor("#0a0d18") : Color.WHITE);

        WebSettings s = web.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        s.setAllowFileAccess(false);
        s.setAllowContentAccess(false);
        CookieManager.getInstance().setAcceptCookie(true);
        web.addJavascriptInterface(new Bridge(), "KizApp");
        web.setWebChromeClient(new WebChromeClient() {
            @Override
            public boolean onShowFileChooser(WebView v, android.webkit.ValueCallback<Uri[]> cb, FileChooserParams params) {
                if (picked != null) picked.onReceiveValue(null);
                picked = cb;
                try {
                    Intent i = params.createIntent();
                    String[] types = params.getAcceptTypes();
                    if (types != null && types.length > 1) {
                        i.setType("*/*");
                        java.util.List<String> mt = new java.util.ArrayList<>();
                        for (String t : types) if (t != null && t.contains("/")) mt.add(t);
                        if (!mt.isEmpty()) i.putExtra(Intent.EXTRA_MIME_TYPES, mt.toArray(new String[0]));
                    }
                    if (params.getMode() == FileChooserParams.MODE_OPEN_MULTIPLE) i.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
                    startActivityForResult(i, PICK);
                    return true;
                } catch (Exception e) {
                    picked = null;
                    return false;
                }
            }
        });
        web.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView v, WebResourceRequest req) {
                Uri u = req.getUrl();
                if ("http".equals(u.getScheme()) && Heimnetz.istLokal(u.getHost())) return false;
                try {
                    startActivity(new Intent(Intent.ACTION_VIEW, u));
                } catch (Exception ignored) {
                }
                return true;
            }

            /** Auch Bilder, Skripte und Abfragen einer Seite nie unverschlüsselt aus dem Internet laden. */
            @Override
            public WebResourceResponse shouldInterceptRequest(WebView v, WebResourceRequest req) {
                Uri u = req.getUrl();
                if (!Heimnetz.gesperrt(u.getScheme(), u.getHost())) return null;
                return new WebResourceResponse("text/plain", "UTF-8", 403, "Gesperrt", null,
                        new ByteArrayInputStream(new byte[0]));
            }

            @Override
            public void onPageStarted(WebView v, String url, android.graphics.Bitmap icon) {
                own = url == null || url.startsWith(home()) || url.startsWith("about:") || url.startsWith("data:");
            }

            @Override
            public void onPageCommitVisible(WebView v, String url) {
                // Erst weg, wenn die Startseite wirklich gezeichnet ist
                v.postVisualStateCallback(1, new WebView.VisualStateCallback() {
                    @Override
                    public void onComplete(long id) {
                        cover.setVisibility(View.GONE);
                    }
                });
            }

            @Override
            public void onPageFinished(WebView v, String url) {
                CookieManager.getInstance().flush();
            }

            @Override
            public void onReceivedError(WebView v, WebResourceRequest req, WebResourceError err) {
                if (req.isForMainFrame() && "127.0.0.1".equals(req.getUrl().getHost())) {
                    loaded = false;
                    showStatus("Die KI-Zentrale startet neu …");
                    waitForBackend();
                }
            }
        });

        explainNotify();
        if (Build.VERSION.SDK_INT >= 33) {
            registerReceiver(finish, new IntentFilter(FINISH), Context.RECEIVER_NOT_EXPORTED);
        } else {
            registerReceiver(finish, new IntentFilter(FINISH));
        }

        // Geheimnis als Cookie für die eigene Oberfläche, bevor sie geladen wird
        CookieManager.getInstance().setCookie("http://127.0.0.1", "kiz_l=" + BackendService.localToken(this) + "; Path=/; HttpOnly; SameSite=Strict");
        CookieManager.getInstance().flush();
        startForegroundService(new Intent(this, BackendService.class));
        showStatus("Die KI-Zentrale startet …");
        waitForBackend();
    }

    /** Steht sofort da, bis die WebView ihr erstes Bild zeigt. Das kann auf einem vollen Handy eine Sekunde dauern. */
    private View cover(int cobalt, boolean night) {
        float d = getResources().getDisplayMetrics().density;
        LinearLayout l = new LinearLayout(this);
        l.setOrientation(LinearLayout.VERTICAL);
        l.setBackgroundColor(night ? Color.parseColor("#0a0d18") : Color.WHITE);
        android.widget.TextView h = new android.widget.TextView(this);
        h.setText(R.string.app_name);
        h.setTextColor(Color.WHITE);
        h.setTextSize(26);
        h.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        h.setBackgroundColor(cobalt);
        h.setPadding((int) (20 * d), (int) (18 * d), (int) (20 * d), (int) (18 * d));
        l.addView(h, new LinearLayout.LayoutParams(-1, -2));
        android.widget.ProgressBar b = new android.widget.ProgressBar(this, null, android.R.attr.progressBarStyleHorizontal);
        b.setIndeterminate(true);
        b.setIndeterminateTintList(android.content.res.ColorStateList.valueOf(cobalt));
        LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(-1, -2);
        p.setMargins((int) (20 * d), (int) (40 * d), (int) (20 * d), 0);
        l.addView(b, p);
        return l;
    }

    // ---------------------------------------------------------------- Benachrichtigung

    private boolean notifyOn() {
        return getSystemService(NotificationManager.class).areNotificationsEnabled();
    }

    /** Erklärt genau einmal, wofür die Benachrichtigung da ist. Danach geht es nur noch unter „Mehr“. */
    private void explainNotify() {
        android.content.SharedPreferences p = getSharedPreferences("hinweise", MODE_PRIVATE);
        if (Build.VERSION.SDK_INT < 33 || notifyOn() || p.getBoolean("benachrichtigung", false)) return;
        new AlertDialog.Builder(this)
                .setTitle("Benachrichtigung erlauben?")
                .setMessage("Die KI-Zentrale läuft weiter, wenn du die App verlässt: Sie lädt Modelle fertig und hält das gestartete Modell bereit.\n\n"
                        + "Die Benachrichtigung zeigt dir, dass sie noch läuft. Mit „Beenden“ darin schaltest du sie aus und bekommst RAM und Akku zurück.\n\n"
                        + "Es kommt nur diese eine, ohne Ton und ohne Werbung. Ohne sie funktioniert alles genauso. Ändern kannst du das unter „Mehr“, „Berechtigungen“.")
                .setPositiveButton("Erlauben", (d, w) -> askNotify())
                .setNegativeButton("Nicht nötig", null)
                .setOnDismissListener(d -> p.edit().putBoolean("benachrichtigung", true).apply())
                .show();
    }

    private void askNotify() {
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            askedAt = SystemClock.elapsedRealtime();
            requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, ASK_NOTIFY);
        } else notifySettings();
    }

    private void notifySettings() {
        try {
            startActivity(new Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, getPackageName()));
        } catch (Exception e) {
            startActivity(new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:" + getPackageName())));
        }
    }

    @Override
    public void onRequestPermissionsResult(int code, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(code, permissions, results);
        if (code != ASK_NOTIFY || results.length == 0) return;
        if (results[0] == PackageManager.PERMISSION_GRANTED) {
            startForegroundService(new Intent(this, BackendService.class)); // zeigt die Benachrichtigung gleich an
        } else if (SystemClock.elapsedRealtime() - askedAt < 500) {
            notifySettings(); // Android hat ohne Fenster abgelehnt, weil schon zweimal „Nicht zulassen“ gewählt wurde
        }
        web.evaluateJavascript("window.kizPerms && window.kizPerms()", null);
    }

    @Override
    protected void onResume() {
        super.onResume();
        updater.resume();
        web.evaluateJavascript("window.kizPerms && window.kizPerms()", null);
    }

    /** Adressen im eigenen Gerät oder Heimnetz bleiben in der App, alles andere öffnet der Browser. */
    private void showStatus(String msg) {
        startedAt = SystemClock.elapsedRealtime();
        web.loadDataWithBaseURL(null, page("<div class='in'><div class='hd'><span id='t'>" + msg + "</span><span id='p'></span></div>"
                + "<div class='bar'><i id='b'></i></div><div class='s' id='s'></div><pre id='l'></pre></div>"
                + "<script>function S(p,t,s,l){var g=function(i){return document.getElementById(i)};g('b').style.width=p+'%';g('p').textContent=p+' %';"
                + "g('t').textContent=t;g('s').textContent=s;g('l').textContent=l}</script>"), "text/html", "UTF-8", null);
    }

    private long startedAt;
    private static final String[] STAGES = {"Die KI-Zentrale startet", "Räumt alte Prozesse auf", "Startet den Dienst", "Wartet auf den Dienst"};
    private static final int[] STAGE_PCT = {5, 15, 35, 55};

    /** Zeigt auf der Startseite, wie weit der Start ist, und die letzten Zeilen aus dem Protokoll. */
    private void showStage(boolean answered) {
        int st = Math.max(0, Math.min(3, BackendService.stage));
        long sec = (SystemClock.elapsedRealtime() - startedAt) / 1000;
        String log = tail(new File(getFilesDir(), "backend.log"), 1200);
        web.evaluateJavascript("window.S&&S(" + (answered ? 72 : STAGE_PCT[st]) + "," + JSONObject.quote(answered ? "Öffnet die Oberfläche" : STAGES[st]) + ","
                + JSONObject.quote(sec >= 2 ? "Seit " + sec + " Sekunden" : "") + "," + JSONObject.quote(log) + ")", null);
    }

    private static String page(String body) {
        return "<!DOCTYPE html><html lang='de'><head><meta name='viewport' content='width=device-width,initial-scale=1'>"
                + "<style>:root{color-scheme:light dark;--b:#fff;--t:#05070d;--l:#cfd7f5;--z:#eef2ff}@media(prefers-color-scheme:dark){:root{--b:#0a0d18;--t:#eef1ff;--l:#28325e;--z:#111833}}body{margin:0;font:16px/1.5 system-ui,sans-serif;background:var(--b);color:var(--t)}"
                + "header{background:#1240e0;color:#fff;padding:18px 20px}h1{margin:0;font-size:26px}h2{font-size:20px;margin:20px 20px 0}p{margin:12px 20px}"
                + "button{display:block;width:calc(100% - 40px);margin:10px 20px;min-height:52px;border-radius:10px;border:1px solid var(--l);background:transparent;color:inherit;font:600 16px system-ui,sans-serif}"
                + "button.p{background:#1240e0;color:#fff;border-color:#1240e0}"
                + ".in{padding:22px 20px}.hd{display:flex;justify-content:space-between;gap:12px;font-weight:600}.bar{height:14px;border-radius:7px;overflow:hidden;background:var(--z);margin:10px 0 6px}"
                + ".bar i{display:block;height:100%;width:3%;background:#1240e0;transition:width .35s ease-out}.s{font-size:14px;opacity:.75;min-height:21px}.in pre{margin:20px 0 0;min-height:7em;font-size:12px}"
                + "pre{margin:12px 20px 30px;padding:12px;border-radius:8px;white-space:pre-wrap;overflow-wrap:anywhere;font-size:11px;line-height:1.45;background:var(--z)}</style></head>"
                + "<body><header><h1>KI-Zentrale</h1></header>" + body + "</body></html>";
    }

    /** Startfehler: Grund, Auswege und ein Bericht, der auf einen Screenshot passt. */
    private void showFailure() {
        String why = "Der Hintergrunddienst antwortet nicht.";
        String log = tail(new File(getFilesDir(), "backend.log"), 1500);
        if (log.contains("Start fehlgeschlagen")) why = "Android hat den Hintergrunddienst nicht starten lassen.";
        else if (log.contains("Backend beendet")) why = "Der Hintergrunddienst ist gleich nach dem Start abgestürzt.";
        long free = getFilesDir().getUsableSpace();
        if (free < 200_000_000L) why = "Auf dem Handy ist fast kein Speicher mehr frei (" + free / 1_000_000 + " MB).";
        web.loadDataWithBaseURL(null, page("<h2>Start hat nicht geklappt</h2><p>" + why + " Deine Chats und Modelle sind noch da.</p>"
                + "<button class='p' onclick=\"KizApp.restart(false)\">Neu versuchen</button>"
                + "<button onclick=\"KizApp.restart(true)\">Sicher starten, ohne Modell</button>"
                + "<button onclick=\"KizApp.shareReport()\">Fehlerbericht teilen</button>"
                + "<button id='w' onclick=\"if(this.dataset.ok){KizApp.wipeModels()}else{this.dataset.ok=1;this.textContent='Wirklich? Noch einmal tippen zum Löschen'}\">Alle geladenen Modelle löschen ("
                + String.format(java.util.Locale.GERMANY, "%.1f GB", Report.size(new File(getFilesDir(), "models")) / 1e9) + ")</button>"
                + "<pre>" + esc(Report.build(this)) + "</pre>"), "text/html", "UTF-8", null);
    }

    private static String esc(String s) {
        return s.replace("&", "&amp;").replace("<", "&lt;");
    }

    private void restartBackend(boolean safe) {
        loaded = false;
        showStatus(safe ? "Sicherer Start ohne Modell …" : "Die KI-Zentrale startet neu …");
        startForegroundService(new Intent(this, BackendService.class).setAction(BackendService.RESTART).putExtra(BackendService.SAFE, safe));
        waitForBackend();
    }

    private void waitForBackend() {
        final int run = ++waitRun;
        new Thread(() -> {
            long t0 = System.currentTimeMillis();
            boolean again = false;
            while (System.currentTimeMillis() - t0 < 32_000 && run == waitRun) {
                if (ping(BackendService.localToken(this))) {
                    ui.post(() -> {
                        if (!loaded && run == waitRun && !isDestroyed()) {
                            loaded = true;
                            showStage(true);
                            web.loadUrl(home());
                        }
                    });
                    return;
                }
                ui.post(() -> {
                    if (!loaded && run == waitRun && !isDestroyed()) showStage(false);
                });
                // Antwortet nach zwölf Sekunden nichts, einmal selbst aufräumen und sicher neu starten
                if (!again && System.currentTimeMillis() - t0 > 12_000) {
                    again = true;
                    ui.post(() -> {
                        if (isDestroyed()) return;
                        showStatus("Der Dienst antwortet nicht. Ich räume auf und starte ihn neu …");
                        startForegroundService(new Intent(this, BackendService.class).setAction(BackendService.RESTART).putExtra(BackendService.SAFE, true));
                    });
                }
                try {
                    Thread.sleep(250);
                } catch (InterruptedException e) {
                    return;
                }
            }
            ui.post(() -> {
                if (run == waitRun && !loaded && !isDestroyed()) showFailure();
            });
        }, "warten").start();
    }

    private static boolean ping(String tok) {
        try {
            HttpURLConnection c = (HttpURLConnection) new URL(home() + "api/ping").openConnection();
            c.setRequestProperty("Cookie", "kiz_l=" + tok);
            c.setConnectTimeout(800);
            c.setReadTimeout(1500);
            int code = c.getResponseCode();
            c.disconnect();
            return code == 200;
        } catch (Exception e) {
            return false;
        }
    }

    static String tail(File f, int max) {
        try (RandomAccessFile r = new RandomAccessFile(f, "r")) {
            long len = r.length();
            long from = Math.max(0, len - max);
            byte[] b = new byte[(int) (len - from)];
            r.seek(from);
            r.readFully(b);
            return new String(b, StandardCharsets.UTF_8).trim();
        } catch (Exception e) {
            return "";
        }
    }

    @Override
    protected void onActivityResult(int code, int result, Intent data) {
        super.onActivityResult(code, result, data);
        if (code != PICK || picked == null) return;
        Uri[] uris = null;
        if (result == RESULT_OK && data != null) {
            if (data.getClipData() != null) {
                uris = new Uri[data.getClipData().getItemCount()];
                for (int i = 0; i < uris.length; i++) uris[i] = data.getClipData().getItemAt(i).getUri();
            } else if (data.getData() != null) {
                uris = new Uri[]{data.getData()};
            }
        }
        picked.onReceiveValue(uris);
        picked = null;
    }

    private void share(String title, String text) {
        try {
            startActivity(Intent.createChooser(new Intent(Intent.ACTION_SEND).setType("text/plain")
                    .putExtra(Intent.EXTRA_SUBJECT, title).putExtra(Intent.EXTRA_TEXT, text), title));
        } catch (Exception ignored) {
        }
    }

    @Override
    public void onBackPressed() {
        if (web.canGoBack()) web.goBack();
        else moveTaskToBack(true);
    }

    @Override
    protected void onDestroy() {
        try {
            unregisterReceiver(finish);
        } catch (Exception ignored) {
        }
        updater.unregister();
        web.destroy();
        super.onDestroy();
    }

    /**
     * Wird in der Oberfläche als window.KizApp sichtbar. installUpdate nimmt nur Adressen aus den
     * eigenen GitHub-Releases an und prüft App, Version und Signatur, bevor etwas installiert wird.
     */
    private class Bridge {
        @JavascriptInterface
        public String version() {
            return updater.version();
        }

        @JavascriptInterface
        public boolean canSelfUpdate() {
            return true;
        }

        /** Warnung, falls sich die Version nicht über die installierte App installieren lässt, sonst "". */
        @JavascriptInterface
        public String updateWarning(String notes, String version) {
            return updater.updateWarning(notes, version);
        }

        @JavascriptInterface
        public void installUpdate(String url) {
            updater.installUpdate(url);
        }

        /** {"notify":true,"install":false} */
        @JavascriptInterface
        public String perms() {
            return "{\"notify\":" + notifyOn() + ",\"install\":" + updater.mayInstall() + "}";
        }

        @JavascriptInterface
        public void askPerm(String what) {
            ui.post(() -> {
                if ("notify".equals(what)) {
                    if (notifyOn()) notifySettings();
                    else askNotify();
                } else if ("install".equals(what)) updater.askInstall();
            });
        }

        /** Ist die erste Fassung unter ihrer alten Kennung noch installiert? */
        @JavascriptInterface
        public boolean oldApp() {
            try {
                getPackageManager().getPackageInfo(OLD_APP, 0);
                return true;
            } catch (PackageManager.NameNotFoundException e) {
                return false;
            }
        }

        /** Öffnet die Rückfrage von Android zum Deinstallieren der alten Fassung, sonst nichts. */
        @JavascriptInterface
        public void removeOldApp() {
            if (own) ui.post(() -> {
                try {
                    startActivity(new Intent(Intent.ACTION_DELETE, Uri.parse("package:" + OLD_APP)));
                } catch (Exception e) {
                    startActivity(new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:" + OLD_APP)));
                }
            });
        }

        /** {"type":"wifi|cell|other|none","metered":true} */
        @JavascriptInterface
        public String network() {
            return Report.network(MainActivity.this);
        }

        @JavascriptInterface
        public String report() {
            return own ? Report.build(MainActivity.this) : "";
        }

        @JavascriptInterface
        public void shareReport() {
            if (own) ui.post(() -> share("KI-Zentrale Fehlerbericht", Report.build(MainActivity.this)));
        }

        @JavascriptInterface
        public void shareText(String title, String text) {
            ui.post(() -> share(title, text));
        }

        @JavascriptInterface
        public void copyText(String text) {
            ui.post(() -> {
                android.content.ClipboardManager cm = getSystemService(android.content.ClipboardManager.class);
                cm.setPrimaryClip(android.content.ClipData.newPlainText("KI-Zentrale", text));
            });
        }

        @JavascriptInterface
        public void restart(boolean safe) {
            if (own) ui.post(() -> restartBackend(safe));
        }

        @JavascriptInterface
        public void wipeModels() {
            if (!own) return;
            new Thread(() -> {
                BackendService.killOrphans();
                Report.delete(new File(getFilesDir(), "models"));
                ui.post(() -> restartBackend(true));
            }, "loeschen").start();
        }

        @JavascriptInterface
        public String errorLog() {
            return updater.readLog();
        }

        @JavascriptInterface
        public void clearErrorLog() {
            updater.clearLog();
        }
    }
}
