package io.github.hiaselabs.kizentrale;

/**
 * Welche Adressen dürfen unverschlüsselt (http) sein? Nur das Handy selbst und Geräte im eigenen Netz.
 * Geprüft wird die ganze IP-Adresse. Namen wie „192.168.boese.de“ sind keine IP-Adressen und fallen durch.
 */
final class Heimnetz {
    private Heimnetz() { }

    static boolean istLokal(String host) {
        if (host == null) return false;
        if (host.equals("localhost")) return true;
        String[] p = host.split("\\.", -1);
        if (p.length != 4) return false;
        int[] n = new int[4];
        for (int i = 0; i < 4; i++) {
            if (!p[i].matches("0|[1-9][0-9]{0,2}")) return false;
            n[i] = Integer.parseInt(p[i]);
            if (n[i] > 255) return false;
        }
        return n[0] == 127 || n[0] == 10
                || n[0] == 192 && n[1] == 168
                || n[0] == 172 && n[1] >= 16 && n[1] <= 31
                || n[0] == 169 && n[1] == 254
                || n[0] == 100 && n[1] >= 64 && n[1] <= 127; // Tailscale
    }

    /** true, wenn die App diese Adresse nicht laden darf: http zu allem außerhalb des eigenen Netzes. */
    static boolean gesperrt(String scheme, String host) {
        return "http".equalsIgnoreCase(scheme) && !istLokal(host);
    }

    /** Selbsttest ohne Android: java Heimnetz.java */
    public static void main(String[] a) {
        String[] ja = {"127.0.0.1", "localhost", "192.168.1.20", "10.0.0.3", "172.16.0.1", "172.31.255.1", "100.101.1.2", "169.254.3.4"};
        String[] nein = {null, "", "192.168.boese.de", "10.boese.de", "172.16.boese.de", "8.8.8.8", "172.32.0.1", "192.168.1", "192.168.1.300",
                "192.168.1.1.boese.de", "github.com", "100.128.0.1", "192.168.01.1", "192.168.1.1."};
        for (String h : ja) if (!istLokal(h) || gesperrt("http", h)) throw new AssertionError(h);
        for (String h : nein) if (istLokal(h) || !gesperrt("HTTP", h) || gesperrt("https", h)) throw new AssertionError(h);
        System.out.println("Heimnetz: ok");
    }
}
