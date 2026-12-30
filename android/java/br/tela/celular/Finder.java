package br.tela.celular;


import org.json.JSONObject;

import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.InetAddress;
import java.net.InterfaceAddress;
import java.net.NetworkInterface;
import java.net.SocketTimeoutException;
import java.nio.charset.StandardCharsets;
import java.util.Collections;

/** Pergunta na rede de casa onde está o Tela (ver helper/phone.go). */
final class Finder {
    private static final int PORT = 47811;
    private static final byte[] QUERY = "TELA-CEL?1".getBytes(StandardCharsets.US_ASCII);
    private static boolean running;

    private Finder() {}

    static void find(MainActivity app) {
        synchronized (Finder.class) {
            if (running) return;
            running = true;
        }
        new Thread(() -> {
            try (DatagramSocket s = new DatagramSocket()) {
                s.setBroadcast(true);
                s.setSoTimeout(700);
                byte[] buf = new byte[1024];
                for (int i = 0; i < 3; i++) { // o Wi-Fi perde broadcast à toa
                    ask(s);
                    long until = System.currentTimeMillis() + 700;
                    while (System.currentTimeMillis() < until) {
                        DatagramPacket p = new DatagramPacket(buf, buf.length);
                        try {
                            s.receive(p);
                        } catch (SocketTimeoutException e) {
                            break;
                        }
                        try {
                            JSONObject o = new JSONObject(new String(p.getData(), 0, p.getLength(), StandardCharsets.UTF_8));
                            if (o.optInt("tela") == 1) app.toPage("pc", o.put("ip", p.getAddress().getHostAddress()));
                        } catch (org.json.JSONException ignored) {
                            // resposta de outro programa
                        }
                    }
                }
            } catch (Exception e) {
                Report.log("erro na busca do PC" + ": " + e);
            } finally {
                synchronized (Finder.class) {
                    running = false;
                }
                app.toPage("find-end", null);
            }
        }).start();
    }

    private static void ask(DatagramSocket s) throws Exception {
        for (NetworkInterface n : Collections.list(NetworkInterface.getNetworkInterfaces())) {
            if (!n.isUp() || n.isLoopback() || n.isPointToPoint()) continue;
            for (InterfaceAddress a : n.getInterfaceAddresses()) {
                InetAddress b = a.getBroadcast();
                if (b == null) continue;
                try {
                    s.send(new DatagramPacket(QUERY, QUERY.length, b, PORT));
                } catch (Exception e) {
                    Report.log("busca em " + b + ": " + e);
                }
            }
        }
    }
}
