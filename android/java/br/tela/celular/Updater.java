package br.tela.celular;

import android.app.PendingIntent;
import android.content.Intent;
import android.content.pm.PackageInstaller;
import android.net.Uri;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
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

    private final Handler main = new Handler(Looper.getMainLooper());
    private File apk; // baixado, à espera do instalador
    private volatile int session = -1; // a instalação atual; respostas das outras não contam
    private volatile boolean asked; // o Android já mostrou a pergunta desta instalação
    private Intent question; // a pergunta que chegou com o app fora da tela
    private boolean retried;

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
            retried = false;
        }
        new Thread(() -> {
            try {
                apk = new File(app.getCacheDir(), "Tela.apk");
                try {
                    download(apk);
                } catch (IOException e) {
                    Report.log("atualização: baixando de novo: " + e);
                    Thread.sleep(1500);
                    download(apk);
                }
                try {
                    commit(false);
                } catch (Exception e) {
                    retry("" + e);
                }
            } catch (Exception e) {
                finish("Não deu para atualizar: " + e.getMessage());
            }
        }).start();
    }

    /** Voltou das configurações do Android: se liberou, segue de onde parou. */
    void onResume() {
        if (question != null) {
            showQuestion();
        } else if (asked && session != -1) {
            // Voltou da pergunta do instalador. Se confirmou, o Android fecha o Tela ao
            // terminar; se não, nem todo celular avisa, e o botão tem que voltar.
            watch(session, 20000, 15, () -> finish("A atualização não terminou."));
        }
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

    /**
     * Entrega o arquivo ao instalador. Do Android 12 em diante, atualizar a si
     * mesmo pode dispensar a pergunta (ask falso), mas nem todo celular aceita:
     * em Xiaomi a instalação falhava, e só dava certo tocando em Atualizar outra
     * vez, porque o Android volta a perguntar se a tentativa se repete em 30 s.
     */
    private void commit(boolean ask) throws IOException {
        PackageInstaller pi = app.getPackageManager().getPackageInstaller();
        PackageInstaller.SessionParams p = new PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL);
        p.setAppPackageName(app.getPackageName());
        if (Build.VERSION.SDK_INT >= 31) {
            p.setRequireUserAction(ask ? PackageInstaller.SessionParams.USER_ACTION_REQUIRED
                    : PackageInstaller.SessionParams.USER_ACTION_NOT_REQUIRED);
        }
        int id = pi.createSession(p);
        synchronized (this) {
            session = id;
            asked = false;
        }
        try (PackageInstaller.Session s = pi.openSession(id)) {
            try (InputStream in = new FileInputStream(apk); OutputStream out = s.openWrite("Tela.apk", 0, apk.length())) {
                copy(in, out, null, 0);
                s.fsync(out);
            }
            Intent i = new Intent(app, InstallReceiver.class);
            InstallReceiver.updater = this;
            int flags = PendingIntent.FLAG_UPDATE_CURRENT | (Build.VERSION.SDK_INT >= 31 ? PendingIntent.FLAG_MUTABLE : 0);
            Report.log("atualização: instalando " + version + (ask ? ", com pergunta" : ", sem pergunta"));
            send("update-progress", "installing", true);
            s.commit(PendingIntent.getBroadcast(app, id, i, flags).getIntentSender());
        }
        if (!ask) watch(id, 60000, 5, () -> {
            if (!asked) retry("o instalador não respondeu");
        });
    }

    /** Daqui a ms, desiste desta instalação, a não ser que o Android ainda esteja trabalhando nela. */
    private void watch(int id, long ms, int more, Runnable giveUp) {
        main.postDelayed(() -> {
            if (session != id) return;
            PackageInstaller.SessionInfo s = app.getPackageManager().getPackageInstaller().getSessionInfo(id);
            if (more > 0 && s != null && s.isActive()) watch(id, ms, more - 1, giveUp);
            else giveUp.run();
        }, ms);
    }

    private void showQuestion() {
        Intent q = question;
        question = null;
        app.startActivity(q);
    }

    /** A instalação falhou sem a pessoa ter cancelado: tenta mais uma vez, perguntando. */
    private void retry(String why) {
        int old;
        synchronized (this) {
            if (retried) return;
            retried = true;
            old = session;
            session = -1;
            question = null;
        }
        Report.log("atualização: a primeira tentativa falhou (" + why + "); tentando com pergunta");
        new Thread(() -> {
            try {
                app.getPackageManager().getPackageInstaller().abandonSession(old);
            } catch (Exception ignored) {
                // já tinha terminado
            }
            try {
                commit(true);
            } catch (Exception e) {
                finish("Não deu para atualizar: " + e.getMessage());
            }
        }).start();
    }

    /** Acabou. Com mensagem, a página mostra o erro e o botão volta. */
    private void finish(String error) {
        synchronized (this) {
            session = -1;
            asked = false;
            question = null;
            busy = false;
        }
        if (apk != null) apk.delete();
        if (error == null) return;
        Report.log("atualização: falhou: " + error);
        fail("update-progress", error);
    }

    /** Resposta do instalador (InstallReceiver). */
    void onStatus(Intent i) {
        int st = i.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE);
        if (i.getIntExtra(PackageInstaller.EXTRA_SESSION_ID, session) != session) return; // de uma tentativa abandonada
        if (st == PackageInstaller.STATUS_PENDING_USER_ACTION) {
            asked = true;
            send("update-progress", "ask", true);
            question = i.getParcelableExtra(Intent.EXTRA_INTENT);
            if (question != null && app.visible()) showQuestion(); // senão, quando voltar (onResume)
            return;
        }
        if (st == PackageInstaller.STATUS_SUCCESS) {
            finish(null);
            return;
        }
        String why = st + " " + i.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE);
        Report.log("atualização: instalador: " + why);
        boolean cancelled = asked && st == PackageInstaller.STATUS_FAILURE_ABORTED;
        if (!cancelled && !retried) retry(why);
        else finish(cancelled ? "Atualização cancelada." : "O Android não aceitou a atualização (" + st + ").");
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
