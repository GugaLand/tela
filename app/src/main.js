'use strict';
// Processo principal do Electron: janela, helper nativo, seleção de captura.
const { app, BrowserWindow, ipcMain, desktopCapturer, screen, shell } = require('electron');
const path = require('path');
const fs = require('fs');
const os = require('os');
const { spawn, execFile } = require('child_process');
const readline = require('readline');

// Reprodução de áudio sem precisar de clique (o espectador já clicou na transmissão).
app.commandLine.appendSwitch('autoplay-policy', 'no-user-gesture-required');
// Sem mDNS no WebRTC: ele abriria um "ouvinte" na rede (porta 5353) e o Windows
// mostraria o aviso do firewall para quem só quer assistir. Usamos os IPs do
// ZeroTier diretamente, então ele não faz falta.
app.commandLine.appendSwitch('disable-features', 'WebRtcHideLocalIpsWithMdns');

// Uma cópia só do app: abrir de novo traz a janela que já está aberta para a
// frente (duas cópias disputariam a pasta de dados e demorariam ~6 s para abrir).
// Em desenvolvimento, a "janela de espectador de teste" (TELA_SHOW_SELF) usa uma
// pasta de dados separada e pode rodar junto.
const devSecondInstance = !app.isPackaged && !!process.env.TELA_SHOW_SELF;
if (devSecondInstance) {
  app.setPath('userData', path.join(app.getPath('appData'), 'Tela-espectador-teste'));
} else if (!app.requestSingleInstanceLock()) {
  app.quit();
}
app.on('second-instance', () => {
  if (win && !win.isDestroyed()) {
    if (win.isMinimized()) win.restore();
    win.show();
    win.focus();
  }
});

const helperDir = app.isPackaged
  ? path.join(process.resourcesPath, 'bin')
  : path.join(__dirname, '..', '..', 'helper', 'bin');
const helperExe = path.join(helperDir, 'tela-helper.exe');

let win = null;
let logStream = null;

function log(...args) {
  const line = `[${new Date().toISOString()}] ${args.join(' ')}\n`;
  if (logStream) logStream.write(line);
  if (!app.isPackaged) process.stdout.write(line);
}

function send(channel, payload) {
  if (win && !win.isDestroyed()) win.webContents.send(channel, payload);
}

// ---------- Configurações ----------
const configPath = () => path.join(app.getPath('userData'), 'config.json');
const DEFAULT_AUDIO_EXCLUDE = ['discord.exe', 'discordptb.exe', 'discordcanary.exe'];
let config = { name: '', peers: [], encoder: '', hardware: null, res: null, fps: null, audioExclude: null };
function loadConfig() {
  try {
    const text = fs.readFileSync(configPath(), 'utf8').replace(/^﻿/, ''); // tolera BOM
    config = { ...config, ...JSON.parse(text) };
  } catch {}
  if (!config.name) config.name = os.userInfo().username;
  if (!Array.isArray(config.audioExclude)) config.audioExclude = DEFAULT_AUDIO_EXCLUDE.slice();
}
function saveConfig() {
  fs.mkdirSync(path.dirname(configPath()), { recursive: true });
  fs.writeFileSync(configPath(), JSON.stringify(config, null, 2));
}

// ---------- Helper ----------
// Roda o helper e entrega cada linha JSON do stdout em onEvent.
function runHelper(args, onEvent, onExit) {
  const child = spawn(helperExe, args, { windowsHide: true, stdio: ['pipe', 'pipe', 'pipe'] });
  readline.createInterface({ input: child.stdout }).on('line', (line) => {
    try { onEvent(JSON.parse(line)); } catch { log('helper stdout:', line); }
  });
  readline.createInterface({ input: child.stderr }).on('line', (line) => log(`helper[${args[0]}]`, line));
  child.on('exit', (code) => onExit && onExit(code));
  child.on('error', (err) => { log('helper erro', err.message); onExit && onExit(-1); });
  return child;
}

function helperOnce(args) {
  return new Promise((resolve) => {
    execFile(helperExe, args, { windowsHide: true, timeout: 120000 }, (err, stdout) => {
      resolve({ code: err ? (err.code ?? 1) : 0, stdout: String(stdout || '') });
    });
  });
}

// ---------- Encoder deste PC ----------
// Descobre (uma vez por abertura) se há encoder de hardware. Isso define o
// padrão de qualidade: 1080p60 com hardware, 720p30 sem.
let probeDone = null;
function probeEncoder() {
  probeDone = new Promise((resolve) => {
    runHelper(['probe'], (ev) => {
      if (ev.event === 'probe' && ev.ok) {
        config.encoder = ev.encoder;
        config.hardware = ev.hardware;
        saveConfig();
        log('encoder detectado:', ev.encoder, 'hardware:', ev.hardware);
      }
    }, () => { send('encoder', { hardware: config.hardware }); resolve(); });
  });
}

// ---------- Descoberta "Ao vivo agora" ----------
let discover = null;
let discoverRestart = null;
function startDiscover() {
  stopDiscover();
  const args = ['discover', '-stdin'];
  const peers = (config.peers || []).filter(Boolean);
  if (peers.length) args.push('-peers', peers.join(','));
  discover = runHelper(args, (ev) => {
    if (ev.event === 'live') {
      // Em desenvolvimento, permite assistir a si mesmo (duas instâncias no mesmo PC).
      if (!app.isPackaged && process.env.TELA_SHOW_SELF) ev.list.forEach((a) => { a.self = false; });
      send('live', ev.list);
    }
    if (ev.event === 'error' && ev.code === 'no_zerotier') send('network', { ok: false });
  }, (code) => {
    if (code !== 0 && discover) {
      // Sem ZeroTier (ou erro): tenta de novo em alguns segundos.
      send('live', []);
      discoverRestart = setTimeout(startDiscover, 4000);
    }
  });
  send('network', { ok: true });
}
function stopDiscover() {
  clearTimeout(discoverRestart);
  if (discover) { const d = discover; discover = null; d.stdin.end(); setTimeout(() => d.kill(), 1000); }
}

// ---------- Seleção de captura ----------
async function listSources() {
  const [sources, monRes] = await Promise.all([
    desktopCapturer.getSources({ types: ['screen', 'window'], thumbnailSize: { width: 384, height: 216 }, fetchWindowIcons: true }),
    helperOnce(['monitors']),
  ]);
  let monitors = [];
  try { monitors = JSON.parse(monRes.stdout); } catch {}
  const displays = screen.getAllDisplays();
  const ownIds = new Set(BrowserWindow.getAllWindows().map((w) => w.getMediaSourceId()));

  const screens = [];
  const windows = [];
  for (const s of sources) {
    if (ownIds.has(s.id)) continue;
    const thumb = s.thumbnail.isEmpty() ? null : s.thumbnail.toDataURL();
    if (s.id.startsWith('screen:')) {
      // Casa o display do Electron com o monitor do helper pela posição física.
      const d = displays.find((x) => String(x.id) === s.display_id);
      let monitorIndex = screens.length;
      if (d) {
        const r = screen.dipToScreenRect(null, d.bounds);
        const m = monitors.find((mm) => mm.x === r.x && mm.y === r.y);
        if (m) monitorIndex = m.index;
      }
      screens.push({ id: s.id, kind: 'screen', name: s.name, thumb, monitorIndex });
    } else {
      const hwnd = s.id.split(':')[1];
      if (!s.name || !thumb) continue;
      windows.push({ id: s.id, kind: 'window', name: s.name, thumb, icon: s.appIcon && !s.appIcon.isEmpty() ? s.appIcon.toDataURL() : null, hwnd });
    }
  }
  screens.forEach((s, i) => { s.name = screens.length > 1 ? `Tela ${i + 1}` : 'Tela inteira'; });
  return { screens, windows };
}

// ---------- Apps tocando som (modo Tela inteira) ----------
const iconCache = new Map();
async function listAudioApps() {
  const res = await helperOnce(['audio-apps', '-ignore-pid', String(process.pid)]);
  let apps = [];
  try { apps = JSON.parse(res.stdout) || []; } catch {}
  for (const a of apps) {
    if (!iconCache.has(a.path)) {
      try { iconCache.set(a.path, (await app.getFileIcon(a.path, { size: 'small' })).toDataURL()); }
      catch { iconCache.set(a.path, null); }
    }
    a.icon = iconCache.get(a.path);
  }
  return apps;
}

// ---------- Transmissão ----------
let broadcast = null;
let broadcastInfo = null;

function startBroadcast(opts) {
  stopBroadcast();
  const args = ['serve', '-stdin', '-name', config.name, '-title', opts.title,
    '-res', String(opts.res ?? 1080), '-fps', String(opts.fps ?? 60),
    // O próprio Tela (e o som de quem você está assistindo) nunca vai no áudio.
    '-parent-pid', String(process.pid),
    '-audio-exclude', (config.audioExclude || []).join(',')];
  if (config.encoder) args.push('-encoder', config.encoder);
  if (opts.kind === 'window') args.push('-hwnd', String(opts.hwnd));
  else args.push('-monitor', String(opts.monitorIndex ?? 0));
  broadcastInfo = { title: opts.title, viewers: 0, starting: true };
  send('broadcast', broadcastInfo);
  const child = runHelper(args, (ev) => {
    if (child !== broadcast) return;
    if (ev.event === 'ready') broadcastInfo = { ...broadcastInfo, starting: false, live: true, hardware: ev.hardware };
    else if (ev.event === 'viewers') broadcastInfo = { ...broadcastInfo, viewers: ev.count };
    else if (ev.event === 'quality') broadcastInfo = { ...broadcastInfo, reduced: ev.reduced, reason: ev.reason };
    else if (ev.event === 'error') broadcastInfo = { ...broadcastInfo, error: ev.code };
    else return;
    send('broadcast', broadcastInfo);
  }, (code) => {
    if (child !== broadcast) return;
    broadcast = null;
    const error = broadcastInfo && broadcastInfo.error ? broadcastInfo.error : (code !== 0 ? 'crashed' : null);
    broadcastInfo = null;
    send('broadcast', error ? { ended: true, error } : null);
  });
  broadcast = child;
}

function stopBroadcast() {
  if (!broadcast) return;
  const b = broadcast;
  broadcast = null;
  broadcastInfo = null;
  b.stdin.end(); // o helper encerra sozinho (e o ffmpeg junto)
  setTimeout(() => { try { b.kill(); } catch {} }, 2000);
  send('broadcast', null);
}

// ---------- IPC ----------
ipcMain.handle('config:get', () => config);
ipcMain.handle('encoder:get', async () => { if (probeDone) await probeDone; return { hardware: config.hardware }; });
ipcMain.handle('config:set', (_e, patch) => {
  const peersChanged = patch.peers && JSON.stringify(patch.peers) !== JSON.stringify(config.peers);
  config = { ...config, ...patch };
  saveConfig();
  if (peersChanged) startDiscover();
  return config;
});
ipcMain.handle('sources:list', () => listSources());
ipcMain.handle('audio:apps', () => listAudioApps());
ipcMain.handle('firewall:check', async () => (await helperOnce(['firewall-check'])).code === 0);
ipcMain.handle('firewall:setup', async () => (await helperOnce(['firewall'])).code === 0);
ipcMain.handle('broadcast:start', (_e, opts) => startBroadcast(opts));
ipcMain.handle('broadcast:stop', () => stopBroadcast());
ipcMain.handle('broadcast:get', () => broadcastInfo);
ipcMain.handle('window:fullscreen', (_e, on) => { if (win) win.setFullScreen(!!on); return win ? win.isFullScreen() : false; });
ipcMain.handle('logs:open', () => shell.openPath(app.getPath('logs')));
ipcMain.on('log', (_e, msg) => log('espectador:', msg));

// ---------- Janela ----------
function createWindow() {
  win = new BrowserWindow({
    width: 1200,
    height: 760,
    minWidth: 820,
    minHeight: 520,
    backgroundColor: '#140b26',
    title: 'Tela',
    icon: path.join(__dirname, '..', 'build', 'icon.png'),
    titleBarStyle: 'hidden',
    titleBarOverlay: { color: '#0b0617', symbolColor: '#f3ecff', height: 32 },
    webPreferences: {
      preload: path.join(__dirname, 'preload.js'),
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
    },
  });
  win.setMenu(null);
  const t0 = Date.now();
  win.webContents.once('dom-ready', () => log(`abertura: dom-ready em ${Date.now() - t0} ms`));
  win.webContents.once('did-finish-load', () => log(`abertura: did-finish-load em ${Date.now() - t0} ms`));
  win.once('ready-to-show', () => log(`abertura: ready-to-show em ${Date.now() - t0} ms`));
  win.loadFile(path.join(__dirname, 'renderer', 'index.html'));
  win.on('enter-full-screen', () => send('fullscreen', true));
  win.on('leave-full-screen', () => send('fullscreen', false));
  if (process.env.TELA_DEVTOOLS) win.webContents.openDevTools({ mode: 'detach' });
  if (!app.isPackaged && process.env.TELA_SHOT) devScreenshots();
}

// Só em desenvolvimento: executa passos de JS na página e tira prints, para testes.
// TELA_SHOT=pasta  TELA_STEPS='[{"js":"...","wait":1500,"shot":"nome"}]'
function devScreenshots() {
  const dir = process.env.TELA_SHOT;
  const steps = JSON.parse(process.env.TELA_STEPS || '[{"wait":2500,"shot":"home"}]');
  win.webContents.once('did-finish-load', async () => {
    for (const s of steps) {
      if (s.js) {
        try { const r = await win.webContents.executeJavaScript(s.js); if (r !== undefined) log('step', JSON.stringify(r)); }
        catch (e) { log('step erro', e.message); }
      }
      await new Promise((r) => setTimeout(r, s.wait || 1000));
      if (s.shot) {
        const img = await win.webContents.capturePage();
        fs.writeFileSync(path.join(dir, s.shot + '.png'), img.toPNG());
      }
    }
    if (!process.env.TELA_KEEP) app.quit();
  });
}

app.whenReady().then(() => {
  fs.mkdirSync(app.getPath('logs'), { recursive: true });
  logStream = fs.createWriteStream(path.join(app.getPath('logs'), 'tela.log'), { flags: 'a' });
  loadConfig();
  createWindow();
  startDiscover();
  probeEncoder();
});

app.on('window-all-closed', () => {
  stopBroadcast();
  stopDiscover();
  app.quit();
});
