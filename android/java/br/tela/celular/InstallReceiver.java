package br.tela.celular;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

/** O instalador do Android responde por aqui (ver Updater.commit). */
public class InstallReceiver extends BroadcastReceiver {
    static Updater updater;

    @Override
    public void onReceive(Context c, Intent i) {
        if (updater != null) updater.onStatus(i);
    }
}
