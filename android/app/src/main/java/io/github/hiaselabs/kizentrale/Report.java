package io.github.hiaselabs.kizentrale;

import android.app.ActivityManager;
import android.app.ApplicationExitInfo;
import android.content.Context;
import android.net.ConnectivityManager;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.os.Build;

import java.io.File;
import java.text.SimpleDateFormat;
import java.util.Date;
import java.util.List;
import java.util.Locale;

/** Baut den Fehlerbericht. Er enthält nur Technik: keine Chats, keine Kennungen, keine Schlüssel. */
final class Report {
    private Report() {
    }

    static String build(Context c) {
        StringBuilder s = new StringBuilder();
        try {
            s.append("App ").append(c.getPackageManager().getPackageInfo(c.getPackageName(), 0).versionName);
        } catch (Exception e) {
            s.append("App ?");
        }
        s.append(", Android ").append(Build.VERSION.RELEASE).append(" (").append(Build.VERSION.SDK_INT).append(")\n");
        s.append(Build.MANUFACTURER).append(' ').append(Build.MODEL);
        if (Build.VERSION.SDK_INT >= 31) s.append(", ").append(Build.SOC_MODEL);
        s.append('\n');
        ActivityManager am = c.getSystemService(ActivityManager.class);
        ActivityManager.MemoryInfo mi = new ActivityManager.MemoryInfo();
        am.getMemoryInfo(mi);
        s.append(String.format(Locale.GERMANY, "RAM %.1f GB, frei %.1f, Grenze %.1f%s\n", mi.totalMem / 1073741824.0,
                mi.availMem / 1073741824.0, mi.threshold / 1073741824.0, mi.lowMemory ? ", KNAPP" : ""));
        File f = c.getFilesDir();
        s.append(String.format(Locale.GERMANY, "Speicher frei %.1f GB, Modelle %.1f GB, Wikipedia %.1f GB\n", f.getUsableSpace() / 1e9,
                size(new File(f, "models")) / 1e9, size(new File(f, "wiki")) / 1e9));
        s.append("Netz ").append(network(c)).append('\n');
        s.append("Dienst ").append(BackendService.running() ? "läuft" : "läuft nicht").append(", Port ").append(BackendService.port).append('\n');
        if (Build.VERSION.SDK_INT >= 30) {
            try {
                List<ApplicationExitInfo> l = am.getHistoricalProcessExitReasons(c.getPackageName(), 0, 10);
                SimpleDateFormat t = new SimpleDateFormat("dd.MM. HH:mm", Locale.GERMANY);
                for (ApplicationExitInfo e : l) {
                    String why = e.getDescription();
                    if (why != null && why.contains("isolated")) continue; // Hilfsprozess der WebView
                    s.append("Beendet ").append(t.format(new Date(e.getTimestamp()))).append(": ").append(reason(e.getReason()));
                    if (String.valueOf(e.getDescription()).contains("umms")) s.append(", Speicherwächter von Xiaomi");
                    if (e.getDescription() != null) s.append(" (").append(e.getDescription()).append(')');
                    s.append('\n');
                }
            } catch (Exception ignored) {
            }
        }
        String last = MainActivity.tail(new File(f, "letzter-start.json"), 1400);
        if (!last.isEmpty()) s.append("Letzter Modellstart ").append(last.replaceAll("\\s*\\n\\s*", " ")).append('\n');
        s.append("Protokoll:\n").append(MainActivity.tail(new File(f, "backend.log"), 1500));
        String old = MainActivity.tail(new File(f, "backend.old.log"), 700);
        if (!old.isEmpty()) s.append("\nDavor:\n").append(old);
        return s.toString();
    }

    private static String reason(int r) {
        switch (r) {
            case ApplicationExitInfo.REASON_LOW_MEMORY: return "zu wenig RAM";
            case ApplicationExitInfo.REASON_CRASH: return "Absturz der App";
            case ApplicationExitInfo.REASON_CRASH_NATIVE: return "Absturz in Systemcode";
            case ApplicationExitInfo.REASON_ANR: return "App hat nicht mehr reagiert";
            case ApplicationExitInfo.REASON_SIGNALED: return "vom System abgeschossen";
            case ApplicationExitInfo.REASON_USER_REQUESTED: return "von dir geschlossen";
            case ApplicationExitInfo.REASON_USER_STOPPED: return "Beenden erzwungen";
            case ApplicationExitInfo.REASON_EXCESSIVE_RESOURCE_USAGE: return "zu viel Verbrauch";
            case ApplicationExitInfo.REASON_EXIT_SELF: return "selbst beendet";
            default: return "Grund " + r;
        }
    }

    static String network(Context c) {
        try {
            ConnectivityManager cm = c.getSystemService(ConnectivityManager.class);
            Network n = cm.getActiveNetwork();
            NetworkCapabilities k = n == null ? null : cm.getNetworkCapabilities(n);
            if (k == null) return "{\"type\":\"none\",\"metered\":false}";
            String t = k.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) || k.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) ? "wifi"
                    : k.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) ? "cell" : "other";
            return "{\"type\":\"" + t + "\",\"metered\":" + cm.isActiveNetworkMetered() + "}";
        } catch (Exception e) {
            return "{\"type\":\"?\",\"metered\":false}";
        }
    }

    static long size(File f) {
        if (java.nio.file.Files.isSymbolicLink(f.toPath())) return 0;
        if (f.isFile()) return f.length();
        long n = 0;
        File[] l = f.listFiles();
        if (l != null) for (File x : l) n += size(x);
        return n;
    }

    static void delete(File f) {
        if (!java.nio.file.Files.isSymbolicLink(f.toPath())) {
            File[] l = f.listFiles();
            if (l != null) for (File x : l) delete(x);
        }
        f.delete();
    }
}
