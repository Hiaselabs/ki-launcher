package io.github.hiaselabs.kizentrale;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.net.ConnectivityManager;
import android.net.LinkProperties;
import android.net.Network;
import android.os.Build;
import android.os.IBinder;
import android.os.PowerManager;

import java.io.File;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.net.InetAddress;
import java.security.SecureRandom;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;

/**
 * Hält das Backend der KI-Zentrale (Go) am Laufen. Es liegt als libkizentrale.so im
 * Bibliotheksordner der App und startet bei Bedarf llama-server (libllamaserver.so).
 */
public class BackendService extends Service {
    /** Wunschport. Hält ihn ein alter, nicht beendbarer Prozess, weicht start() auf einen freien aus. */
    private static final int PORT = 7777;
    static volatile int port = PORT;
    static final String RESTART = "io.github.hiaselabs.kizentrale.RESTART";
    static final String SAFE = "safe";
    static final String STOP = "io.github.hiaselabs.kizentrale.STOP";
    private static final String CHANNEL = "laufend";

    private static volatile Process proc;
    /** Wie weit der Start ist: 0 App offen, 1 räumt auf, 2 startet den Dienst, 3 wartet auf ihn. */
    static volatile int stage;
    private int shownPct = -2;
    private String shownText = "";
    private static final String[] OWN = {"/libkizentrale.so", "/libllamaserver.so", "/libkiwixserve.so"};
    private PowerManager.WakeLock lock;

    /** Geheimnis dieser Installation: Nur die eigene Oberfläche darf das Backend auf 127.0.0.1 ansprechen, andere Apps nicht. */
    static String localToken(Context c) {
        android.content.SharedPreferences p = c.getSharedPreferences("kiz", Context.MODE_PRIVATE);
        String t = p.getString("local", null);
        if (t == null || t.length() < 32) {
            byte[] b = new byte[24];
            new SecureRandom().nextBytes(b);
            StringBuilder sb = new StringBuilder();
            for (byte x : b) sb.append(String.format("%02x", x));
            t = sb.toString();
            p.edit().putString("local", t).commit();
        }
        return t;
    }

    static boolean running() {
        Process p = proc;
        if (p == null) return false;
        try {
            p.exitValue();
            return false;
        } catch (IllegalThreadStateException e) {
            return true;
        }
    }

    @Override
    public void onCreate() {
        super.onCreate();
        NotificationManager nm = getSystemService(NotificationManager.class);
        NotificationChannel ch = new NotificationChannel(CHANNEL, getString(R.string.channel), NotificationManager.IMPORTANCE_LOW);
        nm.createNotificationChannel(ch);
    }

    /** Fortschritt aus dem Backend: Prozent (-1 unbekannt, -2 keiner) und Text für die Benachrichtigung. */
    private void progress(String line) {
        int i = line.indexOf('|');
        if (i < 3) return;
        try {
            shownPct = Integer.parseInt(line.substring(2, i));
        } catch (NumberFormatException e) {
            return;
        }
        shownText = line.substring(i + 1);
        if (running()) getSystemService(NotificationManager.class).notify(1, notification());
    }

    private Notification notification() {
        Intent open = new Intent(this, MainActivity.class).setFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP);
        PendingIntent pi = PendingIntent.getActivity(this, 0, open, PendingIntent.FLAG_IMMUTABLE);
        PendingIntent stop = PendingIntent.getService(this, 1, new Intent(this, BackendService.class).setAction(STOP), PendingIntent.FLAG_IMMUTABLE);
        boolean busy = shownPct > -2 && shownPct < 100;
        Notification.Builder b = new Notification.Builder(this, CHANNEL);
        if (busy) b.setProgress(100, Math.max(0, shownPct), shownPct < 0);
        return b
                .setSmallIcon(R.drawable.ic_stat)
                .setContentTitle(getString(R.string.app_name))
                .setContentText(shownText.isEmpty() ? getString(R.string.running) : shownText)
                .setContentIntent(pi)
                .setOngoing(true)
                .setOnlyAlertOnce(true)
                .addAction(new Notification.Action.Builder((android.graphics.drawable.Icon) null, getString(R.string.stop), stop).build())
                .build();
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent != null && STOP.equals(intent.getAction())) {
            stopEverything();
            return START_NOT_STICKY;
        }
        if (Build.VERSION.SDK_INT >= 34) {
            startForeground(1, notification(), ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE);
        } else {
            startForeground(1, notification());
        }
        if (lock == null) {
            PowerManager pm = getSystemService(PowerManager.class);
            lock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "kizentrale:backend");
            lock.acquire();
        }
        boolean again = intent != null && RESTART.equals(intent.getAction());
        boolean safe = intent != null && intent.getBooleanExtra(SAFE, false);
        if (again || !running()) {
            // Nicht im UI-Thread: Aufräumen kann ein, zwei Sekunden dauern
            new Thread(() -> restart(safe, again), "backend-start").start();
        }
        return START_STICKY;
    }

    /** Beendet alles Alte und startet das Backend frisch. */
    private synchronized void restart(boolean safe, boolean force) {
        if (!force && running()) return;
        try {
            stage = 1;
            shownPct = -2;
            shownText = "";
            Process p = proc;
            proc = null;
            if (p != null) p.destroyForcibly();
            File log = new File(getFilesDir(), "backend.log");
            File old = new File(getFilesDir(), "backend.old.log");
            if (log.length() > 0) {
                old.delete();
                log.renameTo(old);
            }
            int killed = killOrphans();
            port = choosePort();
            writeLog("Start " + new java.text.SimpleDateFormat("dd.MM. HH:mm:ss", java.util.Locale.GERMANY).format(new java.util.Date())
                    + ", Port " + port + ", alte Prozesse beendet: " + killed + (safe ? ", sicherer Start" : ""));
            stage = 2;
            start(safe);
            stage = 3;
        } catch (Exception e) {
            writeLog("Start fehlgeschlagen: " + e);
        }
    }

    /**
     * Wird die App abgeschossen, können Backend und Modellserver weiterleben. Eingefroren halten sie dann
     * den Port und mehrere GB RAM. Eigene Prozesse darf die App sehen und beenden, fremde nicht.
     */
    static int killOrphans() {
        int n = 0;
        File[] ps = new File("/proc").listFiles();
        if (ps == null) return 0;
        for (File d : ps) {
            int pid;
            try {
                pid = Integer.parseInt(d.getName());
            } catch (NumberFormatException e) {
                continue;
            }
            if (pid == android.os.Process.myPid()) continue;
            String cmd = "";
            try (java.io.FileInputStream in = new java.io.FileInputStream(new File(d, "cmdline"))) {
                byte[] b = new byte[512];
                int len = in.read(b);
                if (len > 0) cmd = new String(b, 0, len, "UTF-8");
            } catch (Exception e) {
                continue;
            }
            int end = cmd.indexOf(0);
            String exe = end >= 0 ? cmd.substring(0, end) : cmd;
            for (String o : OWN) {
                if (exe.endsWith(o)) {
                    android.os.Process.killProcess(pid);
                    n++;
                    break;
                }
            }
        }
        return n;
    }

    /** Belegt heißt: Es nimmt jemand Verbindungen an. Auch ein eingefrorener Prozess tut das noch. */
    private static boolean busy(int p) {
        try (java.net.Socket s = new java.net.Socket()) {
            s.connect(new java.net.InetSocketAddress("127.0.0.1", p), 300);
            return true;
        } catch (Exception e) {
            return false;
        }
    }

    private static int choosePort() {
        for (int i = 0; i < 8; i++) {
            if (!busy(PORT)) return PORT;
            try {
                Thread.sleep(200);
            } catch (InterruptedException x) {
                break;
            }
        }
        try (java.net.ServerSocket s = new java.net.ServerSocket(0, 1, InetAddress.getByName("127.0.0.1"))) {
            return s.getLocalPort();
        } catch (Exception e) {
            return PORT;
        }
    }

    private void start(boolean safe) throws Exception {
        String lib = getApplicationInfo().nativeLibraryDir;
        File data = getFilesDir();
        List<String> cmd = new ArrayList<>();
        cmd.add(lib + "/libkizentrale.so");
        cmd.add("--no-browser");
        cmd.add("--port");
        cmd.add(String.valueOf(port));
        cmd.add("--data");
        cmd.add(data.getAbsolutePath());
        cmd.add("--llama");
        cmd.add(lib + "/libllamaserver.so");
        cmd.add("--kiwix");
        cmd.add(lib + "/libkiwixserve.so");
        ProcessBuilder pb = new ProcessBuilder(cmd);
        pb.directory(data);
        pb.redirectErrorStream(true);
        Map<String, String> env = pb.environment();
        env.put("HOME", data.getAbsolutePath());
        env.put("TMPDIR", getCacheDir().getAbsolutePath());
        env.put("LD_LIBRARY_PATH", lib);
        env.put("KIZ_DEVICE", Build.MANUFACTURER + " " + Build.MODEL);
        if (Build.VERSION.SDK_INT >= 31) env.put("KIZ_SOC", Build.SOC_MANUFACTURER + " " + Build.SOC_MODEL);
        else env.put("KIZ_SOC", Build.HARDWARE);
        env.put("KIZ_DNS", dnsServers());
        env.put("KIZ_LOCAL_TOKEN", localToken(this));
        if (safe) env.put("KIZ_SAFE", "1");
        proc = pb.start();
        final Process p = proc;
        Thread t = new Thread(() -> {
            drain(p.getInputStream());
            int code = -1;
            try {
                code = p.waitFor();
            } catch (InterruptedException ignored) {
            }
            if (proc == p) writeLog("Backend beendet, Code " + code);
        }, "backend-log");
        t.setDaemon(true);
        t.start();
    }

    private String dnsServers() {
        StringBuilder sb = new StringBuilder();
        try {
            ConnectivityManager cm = (ConnectivityManager) getSystemService(Context.CONNECTIVITY_SERVICE);
            Network n = cm.getActiveNetwork();
            LinkProperties lp = n == null ? null : cm.getLinkProperties(n);
            if (lp != null) for (InetAddress a : lp.getDnsServers()) {
                if (sb.length() > 0) sb.append(',');
                sb.append(a.getHostAddress());
            }
        } catch (Exception ignored) {
        }
        return sb.toString();
    }

    private static final java.util.regex.Pattern PORT_LINE = java.util.regex.Pattern.compile("Oberfläche:\\s+http://127\\.0\\.0\\.1:(\\d+)/");

    /**
     * Ausgabe des Backends lesen, sonst blockiert es, wenn der Puffer voll ist. Sie landet in backend.log.
     * Zeilen mit @@ sind Fortschritt für die Benachrichtigung und kommen nicht ins Protokoll.
     */
    private void drain(InputStream in) {
        File f = new File(getFilesDir(), "backend.log");
        try (FileOutputStream out = new FileOutputStream(f, true);
             java.io.BufferedReader r = new java.io.BufferedReader(new java.io.InputStreamReader(in, "UTF-8"))) {
            long written = 0;
            boolean portKnown = false;
            String line;
            while ((line = r.readLine()) != null) {
                if (line.startsWith("@@")) {
                    try {
                        progress(line);
                    } catch (Exception ignored) { // eine Benachrichtigung darf das Lesen nie anhalten
                    }
                    continue;
                }
                if (!portKnown) { // Weicht das Backend selbst auf einen anderen Port aus, steht er hier
                    java.util.regex.Matcher m = PORT_LINE.matcher(line);
                    if (m.find()) {
                        port = Integer.parseInt(m.group(1));
                        portKnown = true;
                    }
                }
                if (written < 2_000_000) {
                    byte[] b = (line + "\n").getBytes("UTF-8");
                    out.write(b);
                    written += b.length;
                }
            }
        } catch (Exception ignored) {
        }
    }

    private void writeLog(String s) {
        try (FileOutputStream out = new FileOutputStream(new File(getFilesDir(), "backend.log"), true)) {
            out.write((s + "\n").getBytes("UTF-8"));
        } catch (Exception ignored) {
        }
    }

    private void stopEverything() {
        Process p = proc;
        proc = null;
        if (p != null) p.destroy();
        if (lock != null && lock.isHeld()) lock.release();
        lock = null;
        stopForeground(STOP_FOREGROUND_REMOVE);
        stopSelf();
        sendBroadcast(new Intent(MainActivity.FINISH).setPackage(getPackageName()));
    }

    @Override
    public void onDestroy() {
        Process p = proc;
        proc = null;
        if (p != null) p.destroy();
        if (lock != null && lock.isHeld()) lock.release();
        lock = null;
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }
}
