package br.tela.celular;

import android.app.PendingIntent;
import android.content.Intent;
import android.content.pm.PackageInstaller;
import android.net.Uri;
import android.os.Build;
import android.provider.Settings;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.security.MessageDigest;

/**
 * Atualização pelas releases do GitHub, como no Tela do PC: olha a última
 * release normal, baixa o Tela.apk, confere tamanho e sha256 e instala. O
 * Android só aceita se a assinatura for a mesma do app instalado.
 */
final class Updater {
    private static final String API = "https://api.github.com/repos/GugaLand/tela/releases/latest";

    private final MainActivity app;
    private String url, version, digest;
    private long size;
    private boolean busy, waitingPermission;

    Updater(MainActivity app) {
        this.app = app;
    }

    String version() {
        try {
            return app.getPackageManager().getPackageInfo(app.getPackageName(), 0).versionName;
        } catch (Exception e) {
            return "0.0.0";
        }
    }

    void check() {
        new Thread(() -> {
            try {
                HttpURLConnection c = open(API);
                ByteArrayOutputStream out = new ByteArrayOutputStream();
                try (InputStream in = c.getInputStream()) {
                    copy(in, out, null, 0);
                }
                JSONObject r = new JSONObject(out.toString("UTF-8"));
                String v = r.optString("tag_name").replaceFirst("^v", "");
                JSONArray assets = r.getJSONArray("assets");
                for (int i = 0; i < assets.length(); i++) {
                    JSONObject a = assets.getJSONObject(i);
                    if (!"Tela.apk".equals(a.optString("name")) || compare(v, version()) <= 0) continue;
                    synchronized (this) {
                        version = v;
                        url = a.getString("browser_download_url");
                        size = a.optLong("size");
                        digest = a.optString("digest");
                    }
                    app.toPage("update", new JSONObject().put("version", v));
                    return;
                }
                app.toPage("update", new JSONObject().put("current", true));
            } catch (Exception e) {
                Report.log("atualização: não deu para verificar" + ": " + e);
                fail("update", "Não deu para procurar atualização. Veja a internet do celular.");
            }
        }).start();
    }

    /** Chamado pelo botão "Atualizar". */
    void install() {
        // Fora da Play Store, o Android pede uma vez para liberar o Tela.
        if (!app.getPackageManager().canRequestPackageInstalls()) {
            waitingPermission = true;
            app.runOnUiThread(() -> app.startActivity(new Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                    Uri.parse("package:" + app.getPackageName()))));
            return;
        }
        synchronized (this) {
            if (busy || url == null) return;
            busy = true;
        }
        new Thread(() -> {
            File apk = new File(app.getCacheDir(), "Tela.apk");
            try {
                download(apk);
                commit(apk);
            } catch (Exception e) {
                Report.log("atualização: falhou" + ": " + e);
                fail("update-progress", "Não deu para atualizar: " + e.getMessage());
            } finally {
                apk.delete();
                synchronized (this) {
                    busy = false;
                }
            }
        }).start();
    }

    /** Voltou das configurações do Android: se liberou, segue de onde parou. */
    void onResume() {
        if (!waitingPermission) return;
        waitingPermission = false;
        if (app.getPackageManager().canRequestPackageInstalls()) install();
        else fail("update-progress", "Para atualizar, libere \"Permitir desta fonte\" para o Tela.");
    }

    private void download(File apk) throws Exception {
        MessageDigest sha = MessageDigest.getInstance("SHA-256");
        long got;
        try (InputStream in = open(url).getInputStream(); OutputStream out = new FileOutputStream(apk)) {
            got = copy(in, out, sha, size);
        }
        if (size > 0 && got != size) throw new IOException("o arquivo veio incompleto");
        StringBuilder hex = new StringBuilder("sha256:");
        for (byte b : sha.digest()) hex.append(String.format("%02x", b));
        if (digest.startsWith("sha256:") && !digest.equalsIgnoreCase(hex.toString())) {
            throw new IOException("o arquivo baixado não confere com o do GitHub");
        }
    }

    private void commit(File apk) throws IOException {
        PackageInstaller pi = app.getPackageManager().getPackageInstaller();
        PackageInstaller.SessionParams p = new PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL);
        p.setAppPackageName(app.getPackageName());
        // Do Android 12 em diante, atualizar a si mesmo pode dispensar a pergunta.
        if (Build.VERSION.SDK_INT >= 31) p.setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_NOT_REQUIRED);
        int id = pi.createSession(p);
        try (PackageInstaller.Session s = pi.openSession(id)) {
            try (InputStream in = new FileInputStream(apk); OutputStream out = s.openWrite("Tela.apk", 0, apk.length())) {
                copy(in, out, null, 0);
                s.fsync(out);
            }
            Intent i = new Intent(app, InstallReceiver.class);
            InstallReceiver.updater = this;
            int flags = PendingIntent.FLAG_UPDATE_CURRENT | (Build.VERSION.SDK_INT >= 31 ? PendingIntent.FLAG_MUTABLE : 0);
            s.commit(PendingIntent.getBroadcast(app, id, i, flags).getIntentSender());
        }
        send("update-progress", "installing", true);
    }

    /** Resposta do instalador (InstallReceiver). */
    void onStatus(Intent i) {
        int st = i.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE);
        if (st == PackageInstaller.STATUS_PENDING_USER_ACTION) {
            Intent ask = i.getParcelableExtra(Intent.EXTRA_INTENT);
            if (ask != null) app.startActivity(ask);
        } else if (st != PackageInstaller.STATUS_SUCCESS) {
            Report.log("atualização: instalador: " + st + " " + i.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE));
            fail("update-progress", st == PackageInstaller.STATUS_FAILURE_ABORTED ? "Atualização cancelada."
                    : "O Android não aceitou a atualização (" + st + ").");
        }
    }

    private HttpURLConnection open(String u) throws IOException {
        HttpURLConnection c = (HttpURLConnection) new URL(u).openConnection();
        c.setConnectTimeout(15000);
        c.setReadTimeout(30000);
        c.setRequestProperty("User-Agent", "Tela");
        if (c.getResponseCode() != 200) throw new IOException("o GitHub respondeu " + c.getResponseCode());
        return c;
    }

    private long copy(InputStream in, OutputStream out, MessageDigest sha, long total) throws IOException {
        byte[] b = new byte[64 * 1024];
        long got = 0;
        int last = -1;
        for (int n; (n = in.read(b)) > 0; ) {
            out.write(b, 0, n);
            if (sha != null) sha.update(b, 0, n);
            got += n;
            int pct = total > 0 ? (int) (got * 100 / total) : -1;
            if (pct != last) send("update-progress", "pct", last = pct);
        }
        return got;
    }

    private void fail(String type, String msg) {
        send(type, "error", msg);
    }

    private void send(String type, String k, Object v) {
        try {
            app.toPage(type, new JSONObject().put(k, v));
        } catch (JSONException ignored) {
            // chave fixa: não acontece
        }
    }

    static int compare(String a, String b) {
        String[] x = a.split("[^0-9]+"), y = b.split("[^0-9]+");
        for (int i = 0; i < 3; i++) {
            int d = part(x, i) - part(y, i);
            if (d != 0) return d;
        }
        return 0;
    }

    private static int part(String[] p, int i) {
        return i < p.length && !p[i].isEmpty() ? Integer.parseInt(p[i]) : 0;
    }
}
