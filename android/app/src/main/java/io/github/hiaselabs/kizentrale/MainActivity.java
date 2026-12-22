package io.github.hiaselabs.kizentrale;

import android.Manifest;
import android.app.Activity;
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
import android.view.View;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.webkit.CookieManager;
import android.webkit.JavascriptInterface;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.LinearLayout;

import org.json.JSONObject;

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
    private static final String HOME = "http://127.0.0.1:" + BackendService.PORT + "/";

    private WebView web;
    private View top, bottom;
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
        root.addView(web, new LinearLayout.LayoutParams(-1, 0, 1f));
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
        } else {
            getWindow().setStatusBarColor(cobalt);
        }

        WebSettings s = web.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        s.setAllowFileAccess(false);
        s.setAllowContentAccess(false);
        CookieManager.getInstance().setAcceptCookie(true);
        web.addJavascriptInterface(new Bridge(), "KizApp");
        web.setWebChromeClient(new WebChromeClient());
        web.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView v, WebResourceRequest req) {
                Uri u = req.getUrl();
                if ("http".equals(u.getScheme()) && isLocal(u.getHost())) return false;
                try {
                    startActivity(new Intent(Intent.ACTION_VIEW, u));
                } catch (Exception ignored) {
                }
                return true;
            }

            @Override
            public void onPageFinished(WebView v, String url) {
                CookieManager.getInstance().flush();
            }

            @Override
            public void onReceivedError(WebView v, WebResourceRequest req, WebResourceError err) {
                if (req.isForMainFrame() && req.getUrl().toString().startsWith(HOME)) {
                    loaded = false;
                    showStatus("Die KI-Zentrale startet neu …");
                    waitForBackend();
                }
            }
        });

        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, 1);
        }
        if (Build.VERSION.SDK_INT >= 33) {
            registerReceiver(finish, new IntentFilter(FINISH), Context.RECEIVER_NOT_EXPORTED);
        } else {
            registerReceiver(finish, new IntentFilter(FINISH));
        }

        // Geheimnis als Cookie für die eigene Oberfläche, bevor sie geladen wird
        CookieManager.getInstance().setCookie("http://127.0.0.1:" + BackendService.PORT, "kiz_l=" + BackendService.localToken(this) + "; Path=/; HttpOnly; SameSite=Strict");
        CookieManager.getInstance().flush();
        startForegroundService(new Intent(this, BackendService.class));
        showStatus("Die KI-Zentrale startet …");
        waitForBackend();
    }

    /** Adressen im eigenen Gerät oder Heimnetz bleiben in der App, alles andere öffnet der Browser. */
    static boolean isLocal(String h) {
        if (h == null) return false;
        if (h.equals("127.0.0.1") || h.equals("localhost")) return true;
        if (h.startsWith("192.168.") || h.startsWith("10.")) return true;
        if (h.startsWith("172.")) {
            try {
                int b = Integer.parseInt(h.split("\\.")[1]);
                return b >= 16 && b <= 31;
            } catch (Exception e) {
                return false;
            }
        }
        return h.endsWith(".local");
    }

    private void showStatus(String msg) {
        String html = "<!DOCTYPE html><html><head><meta name='viewport' content='width=device-width,initial-scale=1'>"
                + "<style>:root{color-scheme:light dark}body{margin:0;font:16px/1.5 system-ui,sans-serif;background:light-dark(#fff,#0a0d18);color:light-dark(#05070d,#eef1ff)}"
                + "header{background:#1240e0;color:#fff;padding:22px 20px}h1{margin:0;font-size:30px}p{padding:0 20px}pre{margin:0 20px;white-space:pre-wrap;font-size:12px;opacity:.75}</style></head>"
                + "<body><header><h1>KI-Zentrale</h1></header><p>" + msg + "</p></body></html>";
        web.loadDataWithBaseURL(null, html, "text/html", "UTF-8", null);
    }

    private void waitForBackend() {
        new Thread(() -> {
            long until = System.currentTimeMillis() + 40_000;
            while (System.currentTimeMillis() < until) {
                if (ping(BackendService.localToken(this))) {
                    ui.post(() -> {
                        if (!loaded) {
                            loaded = true;
                            web.loadUrl(HOME);
                        }
                    });
                    return;
                }
                try {
                    Thread.sleep(400);
                } catch (InterruptedException e) {
                    return;
                }
            }
            String log = tail(new File(getFilesDir(), "backend.log"));
            ui.post(() -> showStatus("Die KI-Zentrale ließ sich nicht starten. Schließ die App ganz und öffne sie erneut.</p><pre>" + log.replace("<", "&lt;") + "</pre><p>"));
        }, "warten").start();
    }

    private static boolean ping(String tok) {
        try {
            HttpURLConnection c = (HttpURLConnection) new URL(HOME + "api/status").openConnection();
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

    private static String tail(File f) {
        try (RandomAccessFile r = new RandomAccessFile(f, "r")) {
            long len = r.length();
            long from = Math.max(0, len - 3000);
            byte[] b = new byte[(int) (len - from)];
            r.seek(from);
            r.readFully(b);
            return new String(b, StandardCharsets.UTF_8);
        } catch (Exception e) {
            return "";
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

        @JavascriptInterface
        public void installUpdate(String url) {
            updater.installUpdate(url);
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
