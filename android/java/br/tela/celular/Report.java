package br.tela.celular;

import android.app.Activity;
import android.content.ClipData;
import android.content.ContentValues;
import android.content.Intent;
import android.net.Uri;
import android.os.Build;
import android.provider.MediaStore;
import android.util.Log;
import android.webkit.WebView;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.OutputStream;
import java.io.PrintWriter;
import java.io.StringWriter;
import java.nio.charset.StandardCharsets;
import java.text.SimpleDateFormat;
import java.util.Date;
import java.util.Locale;

/** Registro do app e o "Enviar relatório", como no Tela do PC. */
final class Report {
    private static final long MAX = 1 << 20; // passou de 1 MB, o atual vira o "antigo"
    private static File dir;

    private Report() {}

    static void start(Activity a) {
        dir = a.getFilesDir();
        // Se o app fechar por erro, o motivo fica no registro da próxima vez.
        Thread.UncaughtExceptionHandler old = Thread.getDefaultUncaughtExceptionHandler();
        Thread.setDefaultUncaughtExceptionHandler((t, e) -> {
            StringWriter w = new StringWriter();
            e.printStackTrace(new PrintWriter(w));
            log("ERRO: o app fechou: " + w);
            if (old != null) old.uncaughtException(t, e);
        });
    }

    static synchronized void log(String s) {
        Log.i("Tela", s);
        if (dir == null) return;
        File f = new File(dir, "tela.log");
        if (f.length() > MAX) f.renameTo(new File(dir, "tela-antigo.log"));
        String line = "[" + new SimpleDateFormat("yyyy-MM-dd HH:mm:ss.SSS", Locale.ROOT).format(new Date()) + "] " + s + "\n";
        try (FileOutputStream o = new FileOutputStream(f, true)) {
            o.write(line.getBytes(StandardCharsets.UTF_8));
        } catch (Exception e) {
            Log.w("Tela", "registro", e);
        }
    }

    private static synchronized String read(String name) {
        File f = new File(dir, name);
        if (!f.exists()) return "";
        try (FileInputStream in = new FileInputStream(f)) {
            ByteArrayOutputStream o = new ByteArrayOutputStream();
            byte[] b = new byte[64 * 1024];
            for (int n; (n = in.read(b)) > 0; ) o.write(b, 0, n);
            return o.toString("UTF-8");
        } catch (Exception e) {
            return "(não deu para ler " + name + ": " + e + ")\n";
        }
    }

    private static String build(String version) {
        String all = read("tela-antigo.log") + read("tela.log");
        StringBuilder key = new StringBuilder();
        for (String l : all.split("\n")) {
            if (l.matches(".*(RESUMO|ERRO|erro|=====|ATENÇÃO|segurando|terminou|atualização).*")) key.append(l).append('\n');
        }
        String web = "?";
        if (WebView.getCurrentWebViewPackage() != null) web = WebView.getCurrentWebViewPackage().versionName;
        return "Relatório do Tela no celular " + version + " — " + new SimpleDateFormat("dd/MM/yyyy HH:mm:ss", Locale.ROOT).format(new Date())
                + "\n" + Build.MANUFACTURER + " " + Build.MODEL + " · Android " + Build.VERSION.RELEASE + " · WebView " + web
                + "\n\n--- resumos e erros ---\n" + key + "\n--- registro completo ---\n" + all;
    }

    /** Salva em Downloads e abre o "Compartilhar" do Android. */
    static void share(MainActivity a, String version) {
        String text = build(version);
        Intent i = new Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_SUBJECT, "Relatório do Tela (celular)");
        try {
            if (Build.VERSION.SDK_INT >= 29) {
                ContentValues v = new ContentValues();
                v.put(MediaStore.MediaColumns.DISPLAY_NAME, "Relatorio do Tela celular "
                        + new SimpleDateFormat("yyyy-MM-dd HH-mm", Locale.ROOT).format(new Date()) + ".txt");
                v.put(MediaStore.MediaColumns.MIME_TYPE, "text/plain");
                v.put(MediaStore.MediaColumns.RELATIVE_PATH, "Download");
                Uri u = a.getContentResolver().insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, v);
                if (u == null) throw new java.io.IOException("Downloads não aceitou o arquivo");
                try (OutputStream o = a.getContentResolver().openOutputStream(u)) {
                    o.write(text.getBytes(StandardCharsets.UTF_8));
                }
                i.putExtra(Intent.EXTRA_STREAM, u).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
                i.setClipData(ClipData.newRawUri("Relatório do Tela", u));
            } else { // Android 8 e 9: vai como texto (o fim, que é o que interessa)
                i.putExtra(Intent.EXTRA_TEXT, text.substring(Math.max(0, text.length() - 100_000)));
            }
            a.runOnUiThread(() -> a.startActivity(Intent.createChooser(i, "Enviar relatório")));
        } catch (Exception e) {
            log("erro ao salvar o relatório: " + e);
            a.toPage("report-error", null);
        }
    }
}
