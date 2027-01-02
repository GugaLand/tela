package br.tela.celular;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.app.PictureInPictureParams;
import android.content.pm.ActivityInfo;
import android.content.pm.PackageManager;
import android.content.res.Configuration;
import android.graphics.Color;
import android.graphics.Insets;
import android.os.Build;
import android.os.Bundle;
import android.util.Rational;
import android.view.View;
import android.view.WindowInsets;
import android.view.WindowManager;
import android.webkit.ConsoleMessage;
import android.webkit.JavascriptInterface;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;

import org.json.JSONObject;

/**
 * O app é uma página (assets/) numa WebView, que já traz o WebRTC e o
 * decodificador de vídeo do celular. O Java faz só o que a página não alcança:
 * achar o PC na rede de casa, girar a tela, manter acesa, a janelinha flutuante
 * (picture-in-picture), o relatório e a atualização.
 */
public class MainActivity extends Activity {
    private WebView web;
    private FrameLayout root;
    private boolean fullscreen;
    private Updater updater;
    private boolean started;
    private boolean pipAuto; // assistindo e com a opção ligada: sair do app abre a janelinha
    private Rational pipShape = new Rational(16, 9);

    @SuppressLint({"SetJavaScriptEnabled", "JavascriptInterface"})
    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        Report.start(this);
        root = new FrameLayout(this);
        root.setBackgroundColor(getColor(R.color.fundo));
        web = new WebView(this);
        web.setBackgroundColor(getColor(R.color.fundo));
        root.addView(web);
        setContentView(root);
        updater = new Updater(this);

        web.getSettings().setJavaScriptEnabled(true);
        web.getSettings().setDomStorageEnabled(true);
        web.getSettings().setMediaPlaybackRequiresUserGesture(false);
        web.getSettings().setTextZoom(100);
        // Só a página do próprio app abre aqui: ela tem acesso às funções abaixo.
        web.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView v, WebResourceRequest r) {
                return true;
            }
        });
        web.setWebChromeClient(new WebChromeClient() {
            @Override
            public boolean onConsoleMessage(ConsoleMessage m) {
                if (m.messageLevel() == ConsoleMessage.MessageLevel.ERROR) Report.log("erro na página: " + m.message() + " (linha " + m.lineNumber() + ")");
                return true;
            }
        });
        web.addJavascriptInterface(new Bridge(), "Android");
        // Do Android 15 em diante o app desenha por baixo das barras do sistema.
        root.setOnApplyWindowInsetsListener((v, in) -> {
            if (Build.VERSION.SDK_INT >= 30) {
                Insets bars = in.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout());
                Insets kb = in.getInsets(WindowInsets.Type.ime());
                if (fullscreen || isInPictureInPictureMode()) root.setPadding(0, 0, 0, 0);
                else root.setPadding(bars.left, bars.top, bars.right, Math.max(bars.bottom, kb.bottom));
                return WindowInsets.CONSUMED;
            }
            return v.onApplyWindowInsets(in);
        });
        web.loadUrl("file:///android_asset/index.html");
    }

    /** O app está na tela? Fora dela, o Android não deixa abrir outra por cima. */
    boolean visible() {
        return started;
    }

    /** Manda um aviso para a página: fromApp(tipo, dados). */
    void toPage(String type, JSONObject data) {
        String js = "window.fromApp && fromApp(" + JSONObject.quote(type) + "," + (data == null ? "{}" : data) + ")";
        runOnUiThread(() -> web.evaluateJavascript(js, null));
    }

    // Fora da tela: a página solta a conexão, e o amigo para de enviar o vídeo.
    @Override
    protected void onStop() {
        super.onStop();
        started = false;
        toPage("pause", null);
    }

    @Override
    protected void onStart() {
        super.onStart();
        started = true;
        toPage("resume", null);
    }

    @Override
    protected void onResume() {
        super.onResume();
        updater.onResume();
    }

    @Override
    protected void onDestroy() {
        web.destroy();
        super.onDestroy();
    }

    // Voltar: quem decide é a página (sai do vídeo, volta para a lista); se ela
    // já está no começo, o app vai para o fundo.
    @SuppressLint("GestureBackNavigation")
    @SuppressWarnings("deprecation")
    @Override
    public void onBackPressed() {
        web.evaluateJavascript("!!(window.goBack && goBack())", r -> {
            if (!"true".equals(r)) moveTaskToBack(true);
        });
    }

    // ---------- janelinha flutuante (picture-in-picture) ----------
    private boolean hasPip() {
        return getPackageManager().hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE);
    }

    private PictureInPictureParams pipParams() {
        PictureInPictureParams.Builder b = new PictureInPictureParams.Builder().setAspectRatio(pipShape);
        if (Build.VERSION.SDK_INT >= 31) b.setAutoEnterEnabled(pipAuto).setSeamlessResizeEnabled(true);
        return b.build();
    }

    private void enterPip() {
        boolean ok = false;
        try {
            ok = hasPip() && enterPictureInPictureMode(pipParams());
        } catch (RuntimeException e) {
            Report.log("erro ao abrir a janela flutuante: " + e);
        }
        if (!ok) toPage("pip-denied", null); // desligada para o Tela nas configurações do Android
    }

    // Botão de início durante o vídeo. Do Android 12 em diante o próprio sistema
    // abre a janelinha (setAutoEnterEnabled), com a animação certa.
    @Override
    protected void onUserLeaveHint() {
        super.onUserLeaveHint();
        if (pipAuto && Build.VERSION.SDK_INT < 31) enterPip();
    }

    @Override
    public void onPictureInPictureModeChanged(boolean on, Configuration c) {
        super.onPictureInPictureModeChanged(on, c);
        root.requestApplyInsets();
        toPage(on ? "pip-on" : "pip-off", null);
        // Saiu da janelinha: ou a pessoa voltou para o app, ou fechou no X. No X o
        // app fica parado, e aí a transmissão é encerrada de vez.
        if (!on) root.postDelayed(() -> {
            if (!started) toPage("pip-closed", null);
        }, 500);
    }

    @SuppressWarnings("deprecation")
    private void applyFullscreen(boolean on) {
        fullscreen = on;
        WindowManager.LayoutParams p = getWindow().getAttributes();
        if (Build.VERSION.SDK_INT >= 28) {
            p.layoutInDisplayCutoutMode = on ? WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES
                    : WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_DEFAULT;
            getWindow().setAttributes(p);
        }
        getWindow().getDecorView().setSystemUiVisibility(on
                ? View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY | View.SYSTEM_UI_FLAG_FULLSCREEN | View.SYSTEM_UI_FLAG_HIDE_NAVIGATION
                | View.SYSTEM_UI_FLAG_LAYOUT_STABLE | View.SYSTEM_UI_FLAG_LAYOUT_FULLSCREEN | View.SYSTEM_UI_FLAG_LAYOUT_HIDE_NAVIGATION
                : 0);
        setRequestedOrientation(on ? ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE : ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED);
        root.requestApplyInsets();
    }

    /** O que a página pode chamar (window.Android). Roda fora da thread da tela. */
    private class Bridge {
        @JavascriptInterface
        public void find() {
            Finder.find(MainActivity.this);
        }

        @JavascriptInterface
        public void setFullscreen(boolean on) {
            runOnUiThread(() -> applyFullscreen(on));
        }

        @JavascriptInterface
        public void keepAwake(boolean on) {
            runOnUiThread(() -> {
                if (on) getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
                else getWindow().clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
            });
        }

        @JavascriptInterface
        public boolean hasPip() {
            return MainActivity.this.hasPip();
        }

        @JavascriptInterface
        public void pip() {
            runOnUiThread(MainActivity.this::enterPip);
        }

        /** auto: sair do app agora abre a janelinha. w e h: formato do vídeo. */
        @JavascriptInterface
        public void pipReady(boolean auto, int w, int h) {
            runOnUiThread(() -> {
                pipAuto = auto;
                // O Android só aceita formatos entre 1:2,39 e 2,39:1.
                float r = w > 0 && h > 0 ? (float) w / h : 16f / 9;
                pipShape = r > 2.35f ? new Rational(235, 100) : r < 0.43f ? new Rational(43, 100) : w > 0 && h > 0 ? new Rational(w, h) : new Rational(16, 9);
                if (hasPip()) setPictureInPictureParams(pipParams());
            });
        }

        /** Cor de fundo do tema, também atrás das barras do sistema. */
        @SuppressWarnings("deprecation")
        @JavascriptInterface
        public void setColors(String top, String bottom) {
            int t = Color.parseColor(top), b = Color.parseColor(bottom);
            runOnUiThread(() -> {
                root.setBackgroundColor(t);
                web.setBackgroundColor(t);
                getWindow().setStatusBarColor(t);
                getWindow().setNavigationBarColor(b);
            });
        }

        @JavascriptInterface
        public void report() {
            new Thread(() -> Report.share(MainActivity.this, updater.version())).start();
        }

        @JavascriptInterface
        public String version() {
            return updater.version();
        }

        @JavascriptInterface
        public String device() {
            return Build.MANUFACTURER + " " + Build.MODEL;
        }

        @JavascriptInterface
        public void checkUpdate() {
            updater.check();
        }

        @JavascriptInterface
        public void installUpdate() {
            updater.install();
        }

        @JavascriptInterface
        public void log(String s) {
            Report.log(s.length() > 1500 ? s.substring(0, 1500) : s);
        }
    }
}
