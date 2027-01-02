'use strict';
// Processo principal do Electron: janela, helper nativo, seleção de captura.
const { app, BrowserWindow, ipcMain, desktopCapturer, screen, shell, Tray, Menu, nativeImage, globalShortcut, clipboard, net } = require('electron');
const crypto = require('crypto');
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
let secondCopy = false;
const devSecondInstance = !app.isPackaged && !!process.env.TELA_SHOW_SELF;
if (devSecondInstance) {
  app.setPath('userData', path.join(app.getPath('appData'), 'Tela-espectador-teste'));
} else if (!app.requestSingleInstanceLock()) {
  // A outra cópia já foi avisada (second-instance). Sai antes de abrir qualquer
  // coisa: com app.quit() o "ready" ainda rodava e esta cópia chegava a mexer
  // nos atalhos, no helper e na pasta da atualização da que está aberta.
  secondCopy = true;
  app.exit(0);
}
app.on('second-instance', (_e, argv) => {
  const l = launcherFromArgv(argv);
  if (l) launcherPath = l;
  showWindow();
});

// Caminho do Tela.exe (lançador portátil) que a pessoa abriu: a atualização
// automática troca esse arquivo, para a próxima abertura já ser a versão nova.
function launcherFromArgv(argv) {
  const a = (argv || []).find((x) => /^"?--tela-launcher=/.test(x));
  return a ? a.replace(/^"?--tela-launcher=/, '').replace(/"$/, '') : null;
}
let launcherPath = launcherFromArgv(process.argv);

// "Decodificar o vídeo pelo processador" (Configurações): em alguns PCs o
// decodificador da placa de vídeo não aceita a transmissão de certos amigos e
// pede imagem nova sem parar. O Chromium só lê essa opção ao abrir, então ela é
// lida aqui, antes de tudo, e mudar exige reabrir o Tela.
let softwareDecode = false;
try {
  const c = JSON.parse(fs.readFileSync(path.join(app.getPath('userData'), 'config.json'), 'utf8').replace(/^﻿/, ''));
  softwareDecode = c.softwareDecode === true;
} catch {}
if (softwareDecode) app.commandLine.appendSwitch('disable-accelerated-video-decode');

function showWindow() {
  if (!win || win.isDestroyed()) return;
  if (win.isMinimized()) win.restore();
  win.show();
  win.focus();
}

const helperDir = app.isPackaged
  ? path.join(process.resourcesPath, 'bin')
  : path.join(__dirname, '..', '..', 'helper', 'bin');
const bundledFfmpeg = path.join(helperDir, 'ffmpeg.exe');
let stableFfmpeg = null;
const ffmpegPath = () => (stableFfmpeg && fs.existsSync(stableFfmpeg) ? stableFfmpeg : bundledFfmpeg);
let helperExe = path.join(helperDir, 'tela-helper.exe');

// Firewall: a regra do Windows vale para o caminho exato do programa, e cada
// versão do Tela fica numa pasta diferente — então o Windows pedia permissão de
// novo a cada atualização. O helper (é ele que recebe as conexões) passa a rodar
// sempre de %LOCALAPPDATA%\Tela\bin, copiado de lá quando a versão muda.
function useStableHelper() {
  if (!app.isPackaged || !process.env.LOCALAPPDATA) return;
  const dir = path.join(process.env.LOCALAPPDATA, 'Tela', 'bin');
  const dst = path.join(dir, 'tela-helper.exe');
  try {
    const fresh = fs.readFileSync(helperExe);
    let same = false;
    try { same = fresh.equals(fs.readFileSync(dst)); } catch {}
    if (!same) {
      fs.mkdirSync(dir, { recursive: true });
      const tmp = dst + '.novo';
      fs.writeFileSync(tmp, fresh);
      fs.renameSync(tmp, dst);
    }
    helperExe = dst;
    log('helper em lugar fixo:', dst, same ? '(já estava atualizado)' : '(copiado agora)');
  } catch (e) {
    log('não deu para usar o helper em lugar fixo (segue o da pasta da versão):', e.message);
  }
}

// O ffmpeg também fica em %LOCALAPPDATA%\Tela\bin, mas por outro motivo: até a
// 2.1.4, abrir um Tela.exe de outra versão apagava a pasta da versão aberta
// (portable.nsi), e a pessoa ficava sem transmitir (no_ffmpeg). É um segundo
// nome para o mesmo arquivo (hard link): não ocupa mais espaço, e apagar a pasta
// da versão não o apaga.
function useStableFfmpeg() {
  if (!app.isPackaged || !process.env.LOCALAPPDATA) return;
  const dir = path.join(process.env.LOCALAPPDATA, 'Tela', 'bin');
  const name = `ffmpeg-${app.getVersion()}.exe`;
  const dst = path.join(dir, name);
  const stat = (p) => { try { return fs.statSync(p, { bigint: true }); } catch { return null; } };
  try {
    const from = stat(bundledFfmpeg);
    const to = stat(dst);
    if (from && !(to && to.ino === from.ino && to.dev === from.dev)) {
      fs.mkdirSync(dir, { recursive: true });
      const tmp = dst + '.novo';
      fs.rmSync(tmp, { force: true });
      fs.linkSync(bundledFfmpeg, tmp);
      fs.renameSync(tmp, dst);
    }
    if (from || to) stableFfmpeg = dst;
  } catch (e) {
    log('não deu para guardar o ffmpeg em lugar fixo (segue o da pasta da versão):', e.message);
  }
  // Os de versões anteriores (se algum estiver em uso, fica para a próxima).
  try {
    for (const f of fs.readdirSync(dir)) {
      if (/^ffmpeg-.*\.exe(\.novo)?$/.test(f) && f !== name) fs.rm(path.join(dir, f), { force: true }, () => {});
    }
  } catch {}
}

let win = null;
let logStream = null;
const logFile = () => path.join(app.getPath('logs'), 'tela.log');

function log(...args) {
  const line = `[${new Date().toISOString()}] ${args.join(' ')}\n`;
  if (logStream) logStream.write(line);
  if (!app.isPackaged) process.stdout.write(line);
}

function send(channel, payload) {
  if (win && !win.isDestroyed()) win.webContents.send(channel, payload);
  if (channel === 'broadcast') updateTray();
}

// ---------- Configurações ----------
const configPath = () => path.join(app.getPath('userData'), 'config.json');
const DEFAULT_AUDIO_EXCLUDE = ['discord.exe', 'discordptb.exe', 'discordcanary.exe'];
let config = { name: '', peers: [], encoder: '', hardware: null, res: null, fps: null, audioExclude: null,
  theme: 'sunset', closeToTray: true, trayHintShown: false };

// Temas: cores da barra de título nativa (botões minimizar/maximizar/fechar).
const THEMES = {
  sunset: { bg: '#140b26', bar: '#0b0617', symbols: '#f3ecff' },
  neon: { bg: '#060a1f', bar: '#03050f', symbols: '#e6f6ff' },
  classic: { bg: '#313338', bar: '#1e1f22', symbols: '#b5bac1' },
  aurora: { bg: '#07142a', bar: '#040a17', symbols: '#e6fff7' },
  oceano: { bg: '#06304f', bar: '#021320', symbols: '#e6f7ff' },
  sakura: { bg: '#2a1838', bar: '#1a0e24', symbols: '#fff0f6' },
  grafite: { bg: '#121318', bar: '#0b0c10', symbols: '#e8e8f0' },
  floresta: { bg: '#0b1a15', bar: '#050f0b', symbols: '#eafff2' },
  vulcao: { bg: '#1a0b08', bar: '#0d0504', symbols: '#fff0ea' },
  galaxia: { bg: '#0b0820', bar: '#050312', symbols: '#f0ecff' },
  chuva: { bg: '#0d0818', bar: '#07060f', symbols: '#f3e9ff' },
  pixel: { bg: '#1b1444', bar: '#0e0b29', symbols: '#f4f0ff' },
  custom: null, // "Personalizado": as cores saem do config.customTheme
};
const CustomTheme = require('./renderer/custom-theme.js');
const themeColors = () => (config.theme === 'custom' ? CustomTheme.derive(config.customTheme) : THEMES[config.theme] || THEMES.sunset);

// Atalhos (formato do Electron). fullscreen/mute só valem com o Tela em foco;
// pip/pipMute/next/prev são globais: funcionam de dentro do jogo.
const DEFAULT_HOTKEYS = { fullscreen: 'F', mute: 'M', pip: 'Ctrl+Alt+P', pipMute: 'Ctrl+Alt+M', next: 'Ctrl+Alt+Right', prev: 'Ctrl+Alt+Left' };
const GLOBAL_HOTKEYS = ['pip', 'pipMute', 'next', 'prev'];
function loadConfig() {
  try {
    const text = fs.readFileSync(configPath(), 'utf8').replace(/^﻿/, ''); // tolera BOM
    config = { ...config, ...JSON.parse(text) };
  } catch {}
  if (!config.name) config.name = os.userInfo().username;
  if (!Array.isArray(config.audioExclude)) config.audioExclude = DEFAULT_AUDIO_EXCLUDE.slice();
  if (!Object.hasOwn(THEMES, config.theme)) config.theme = 'sunset';
  if (config.customTheme) config.customTheme = CustomTheme.normalize(config.customTheme);
  if (typeof config.closeToTray !== 'boolean') config.closeToTray = true;
  config.hotkeys = { ...DEFAULT_HOTKEYS, ...(config.hotkeys || {}) };
}

// ---------- Atalhos globais (funcionam com o jogo em foco) ----------
let hotkeyStatus = {};
function registerGlobalHotkeys() {
  globalShortcut.unregisterAll();
  hotkeyStatus = {};
  for (const action of GLOBAL_HOTKEYS) {
    const acc = config.hotkeys[action];
    if (!acc) { hotkeyStatus[action] = 'off'; continue; }
    let ok = false;
    try { ok = globalShortcut.register(acc, () => runHotkey(action)); } catch { ok = false; }
    hotkeyStatus[action] = ok ? 'ok' : 'busy';
    if (!ok) log(`atalho "${action}" (${acc}) não foi registrado: outro programa já usa`);
  }
  send('hotkeys', hotkeyStatus);
}
// Executa na página como se fosse um clique: a janela flutuante (picture in
// picture) do Chromium só abre a partir de um gesto do usuário.
function runHotkey(action) {
  if (!win || win.isDestroyed()) return;
  win.webContents.executeJavaScript(`window.__telaHotkey && window.__telaHotkey(${JSON.stringify(action)})`, true).catch(() => {});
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
    runHelper(['probe', '-ffmpeg', ffmpegPath()], (ev) => {
      if (ev.event === 'probe' && ev.ok) {
        config.encoder = ev.encoder;
        config.hardware = ev.hardware;
        saveConfig();
        log('encoder detectado:', ev.encoder, 'hardware:', ev.hardware);
      } else if (ev.event === 'probe') {
        log('ATENÇÃO: nenhum encoder funcionou no teste ao abrir', ev.error || '');
      }
    }, () => { send('encoder', { hardware: config.hardware }); resolve(); });
  });
}

// ---------- Carga do PC (para o registro) ----------
// O helper lê processador e placa de vídeo a cada 5 s. A cada 10 s, só enquanto
// você assiste ou transmite, vai uma linha para o registro: assim dá para ver se
// uma travada coincidiu com o PC ou a placa de vídeo no limite.
let sysload = null;
let lastLoad = null;
let diagState = { watching: 0, pip: false };
function startSysLoad() {
  sysload = runHelper(['sysload', '-stdin'], (ev) => { if (ev.event === 'load') lastLoad = ev; }, (code) => {
    sysload = null;
    if (code !== 0) log('medidor de carga parou (código', code + ')');
  });
}
ipcMain.on('diag:state', (_e, st) => { diagState = { watching: Number(st && st.watching) || 0, pip: !!(st && st.pip) }; });
setInterval(() => {
  const live = !!broadcast;
  if (!live && !diagState.watching) return;
  const l = lastLoad;
  const video = l && l.gpuCodec && !l.gpuEnc && !l.gpuDec ? `vídeo (codificar + decodificar) ${l.gpuCodec}%`
    : l ? `codificando ${l.gpuEnc}%, decodificando ${l.gpuDec}%` : '';
  const load = l ? `processador ${l.cpu}%, placa de vídeo: jogo/desenho ${l.gpu3d}%, ${video}` : 'sem leitura';
  const b = broadcastInfo;
  const what = [live && b ? `transmitindo ${b.res ? b.res + 'p' : 'fonte'} ${b.fps} fps (${b.viewers || 0} assistindo${b.reduced ? ', qualidade reduzida: ' + b.reason : ''})` : null,
    diagState.watching ? `assistindo ${diagState.watching}${diagState.pip ? ' na janela flutuante' : ''}` : null].filter(Boolean).join(' e ');
  log(`carga do PC: ${load} · ${what}`);
}, 10000);

// ---------- Descoberta "Ao vivo agora" ----------
let discover = null;
let discoverRestart = null;
function startDiscover() {
  stopDiscover();
  const args = ['discover', '-stdin'];
  const peers = (config.peers || []).filter(Boolean);
  if (peers.length) args.push('-peers', peers.join(','));
  const child = runHelper(args, (ev) => {
    if (ev.event === 'live') {
      // Em desenvolvimento, permite assistir a si mesmo (duas instâncias no mesmo PC).
      if (!app.isPackaged && process.env.TELA_SHOW_SELF) ev.list.forEach((a) => { a.self = false; });
      send('live', ev.list);
      phoneLive(ev.list);
      checkNewLive(ev.list);
    }
    if (ev.event === 'error' && ev.code === 'no_zerotier') send('network', { ok: false });
  }, (code) => {
    // Parou sem o Tela pedir (stopDiscover zera "discover" antes): religa.
    // Antes só religava com código de erro; se saísse com 0 a lista congelava
    // e quem entrasse ao vivo depois não aparecia até reabrir o Tela.
    if (discover === child) {
      discover = null;
      log(`busca "ao vivo agora" parou (código ${code}): lista esvaziada, tentando de novo em 4 s`);
      send('live', []);
      phoneLive([]);
      discoverRestart = setTimeout(startDiscover, 4000);
    }
  });
  discover = child;
  log(`busca "ao vivo agora" iniciada${peers.length ? ' (IPs extras: ' + peers.join(', ') + ')' : ''}`);
  send('network', { ok: true });
}
function stopDiscover() {
  clearTimeout(discoverRestart);
  if (discover) { const d = discover; discover = null; d.stdin.end(); setTimeout(() => d.kill(), 1000); }
}

// ---------- Ver no celular ----------
// O app do Android (pasta android/) não usa o ZeroTier: o helper recebe a
// transmissão do amigo e repassa pela rede de casa (helper/phone.go). Só roda
// com a opção ligada nas Configurações. config.phoneKey é a chave que o celular
// recebe ao digitar o código; trocar a chave desconecta todos.
let phone = null;
let phoneRestart = null;
let phoneList = [];
let phoneState = { on: false };
function setPhoneState(patch) {
  phoneState = { ...phoneState, ...patch };
  send('phone', phoneState);
}
const phoneSay = (msg) => { if (phone && phone.stdin.writable) phone.stdin.write(JSON.stringify(msg) + '\n'); };
function phoneInit() { phoneSay({ cmd: 'init', key: config.phoneKey, name: config.name }); }
function phoneLive(list) { phoneList = list; phoneSay({ cmd: 'live', list }); }
function startPhone() {
  stopPhone();
  if (!config.phoneOn) return;
  if (!config.phoneKey) { config.phoneKey = crypto.randomBytes(24).toString('base64url'); saveConfig(); }
  const args = ['phone', '-stdin'];
  if (!app.isPackaged && process.env.TELA_TEST_IP) args.push('-ip', process.env.TELA_TEST_IP); // só testes
  setPhoneState({ on: true, ok: false, error: '', phones: 0 });
  const child = runHelper(args, (ev) => {
    if (child !== phone) return;
    if (ev.event === 'phone') setPhoneState(ev.ok ? { ok: true, error: '', code: ev.code, ips: ev.ips } : { ok: false, error: ev.error });
    else if (ev.event === 'phone-code') setPhoneState({ code: ev.code });
    else if (ev.event === 'phones') setPhoneState({ phones: ev.count });
  }, (code) => {
    if (child !== phone) return;
    phone = null;
    log(`celular: o repasse parou (código ${code}); tentando de novo em 10 s`);
    setPhoneState({ ok: false, phones: 0, error: phoneState.error || 'parou' });
    phoneRestart = setTimeout(startPhone, 10000);
  });
  child.stdin.on('error', () => {}); // o helper pode sair antes de ler
  phone = child;
  phoneInit();
  phoneLive(phoneList);
  log('celular: "Ver no celular" ligado');
}
function stopPhone() {
  clearTimeout(phoneRestart);
  if (phone) { const p = phone; phone = null; p.stdin.end(); setTimeout(() => p.kill(), 1000); }
}
ipcMain.handle('phone:get', () => phoneState);
ipcMain.handle('phone:set', (_e, on) => {
  config.phoneOn = !!on;
  saveConfig();
  if (on) startPhone();
  else { stopPhone(); phoneState = { on: false }; send('phone', phoneState); log('celular: "Ver no celular" desligado'); }
  return phoneState;
});
ipcMain.handle('phone:forget', () => {
  config.phoneKey = crypto.randomBytes(24).toString('base64url');
  saveConfig();
  phoneInit();
  log('celular: chave trocada, todos desconectados');
});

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
// Para reiniciar sozinho se o helper cair: as opções da transmissão atual, o
// identificador (o mesmo após reiniciar, para quem assiste reconectar) e as
// quedas recentes (no máximo 3 reinícios em 2 minutos).
let wantLive = false;
let liveOpts = null;
let liveId = null;
let crashTimes = [];

function startBroadcast(opts, restart = false) {
  if (broadcast || !restart) stopBroadcast();
  wantLive = true;
  liveOpts = opts;
  if (!restart || !liveId) liveId = require('crypto').randomBytes(6).toString('hex');
  const args = ['serve', '-stdin', '-ffmpeg', ffmpegPath(), '-id', liveId, '-name', config.name, '-title', opts.title,
    '-res', String(opts.res ?? 1080), '-fps', String(opts.fps ?? 60),
    `-point=${config.allowPoint !== false}`,
    // O próprio Tela (e o som de quem você está assistindo) nunca vai no áudio.
    '-parent-pid', String(process.pid),
    '-audio-exclude', (config.audioExclude || []).join(',')];
  if (config.encoder) args.push('-encoder', config.encoder);
  // A internet não aguentou a imagem mais nítida duas vezes: por um dia, só
  // tenta com menos dados que aquilo.
  const bad = config.boostBad;
  if (bad && bad.kbps > 0 && Date.now() - bad.at < 24 * 3600e3) args.push('-boost-max', String(bad.kbps - 1));
  if (!app.isPackaged && process.env.TELA_PORT) args.push('-port', process.env.TELA_PORT); // só testes
  if (!app.isPackaged && process.env.TELA_TEST_IP) args.push('-ip', process.env.TELA_TEST_IP); // teste sem aparecer para os amigos
  if (opts.kind === 'window') args.push('-hwnd', String(opts.hwnd));
  else args.push('-monitor', String(opts.monitorIndex ?? 0));
  broadcastInfo = { title: opts.title, viewers: 0, starting: true, res: opts.res ?? 1080, fps: opts.fps ?? 60 };
  send('broadcast', broadcastInfo);
  log(`transmissão: iniciando ${opts.kind === 'window' ? 'janela' : 'tela ' + (opts.monitorIndex ?? 0)} "${opts.title}"`,
    `${opts.res ?? 1080}p ${opts.fps ?? 60} fps, encoder salvo: ${config.encoder || 'nenhum'}${restart ? ' (reinício)' : ''}`);
  const child = runHelper(args, (ev) => {
    if (child !== broadcast) return;
    // ips/port/id: para o app mostrar a prévia da própria transmissão.
    if (ev.event === 'ready') broadcastInfo = { ...broadcastInfo, starting: false, live: true, hardware: ev.hardware, ips: ev.ips, port: ev.port, id: liveId };
    else if (ev.event === 'viewers') broadcastInfo = { ...broadcastInfo, viewers: ev.count, viewerNames: ev.names || [], viewerLight: ev.light || [] };
    else if (ev.event === 'point') { showPointer(ev); return; }
    else if (ev.event === 'boost_bad') { config.boostBad = { at: Date.now(), kbps: ev.kbps }; saveConfig(); return; }
    else if (ev.event === 'quality') broadcastInfo = { ...broadcastInfo, reduced: ev.reduced, reason: ev.reason };
    else if (ev.event === 'error') { broadcastInfo = { ...broadcastInfo, error: ev.code }; log('transmissão: erro', ev.code, ev.detail || ''); }
    else return;
    send('broadcast', broadcastInfo);
  }, (code) => {
    if (child !== broadcast) return;
    broadcast = null;
    const error = broadcastInfo && broadcastInfo.error ? broadcastInfo.error : (code !== 0 ? 'crashed' : null);
    if (error === 'crashed' && wantLive && liveOpts) {
      const now = Date.now();
      crashTimes = crashTimes.filter((t) => now - t < 120000);
      if (crashTimes.length < 3) {
        crashTimes.push(now);
        log(`transmissão: o helper caiu (código ${code}); reiniciando sozinho (${crashTimes.length}/3)`);
        broadcastInfo = { ...(broadcastInfo || { title: liveOpts.title, viewers: 0 }), starting: true };
        send('broadcast', broadcastInfo);
        setTimeout(() => { if (wantLive && !broadcast) startBroadcast(liveOpts, true); }, 1000);
        return;
      }
    }
    wantLive = false;
    broadcastInfo = null;
    closePointers();
    if (error) log(`transmissão: terminou com erro "${error}" (código ${code})`);
    send('broadcast', error ? { ended: true, error } : null);
  });
  broadcast = child;
}

function stopBroadcast() {
  wantLive = false;
  closePointers();
  if (!broadcast) {
    if (broadcastInfo) { broadcastInfo = null; send('broadcast', null); } // estava reiniciando
    return;
  }
  const b = broadcast;
  broadcast = null;
  broadcastInfo = null;
  // O helper encerra sozinho (e o ffmpeg junto), avisando antes quem assiste.
  const exited = new Promise((r) => { if (b.exitCode !== null) r(); else b.once('exit', r); });
  stoppingHelpers.add(exited);
  exited.then(() => stoppingHelpers.delete(exited));
  b.stdin.end();
  setTimeout(() => { try { b.kill(); } catch {} }, 2000);
  send('broadcast', null);
}

// O Windows encerra o helper junto com o Tela. Se o Tela fechar logo depois de
// parar a transmissão, o aviso "terminou" não sai e quem assiste fica em
// "Reconectando…". Então, antes de fechar, espera o helper se despedir (até 2 s).
const stoppingHelpers = new Set();
function helpersGone(maxMs = 2000) {
  if (!stoppingHelpers.size) return Promise.resolve();
  return Promise.race([Promise.all([...stoppingHelpers]), new Promise((r) => setTimeout(r, maxMs))]);
}

// ---------- Atualização automática (releases do GitHub) ----------
// Ao abrir e a cada 6 h, olha a última release normal (pre-release não conta).
// Se for mais nova, a tela inicial mostra "Atualizar": baixa o Tela.exe novo,
// confere o tamanho e o sha256, fecha este e troca o arquivo que a pessoa abriu.
const UPDATE_API = 'https://api.github.com/repos/GugaLand/tela/releases/latest';
const updateDir = () => path.join(process.env.LOCALAPPDATA || app.getPath('temp'), 'Tela', 'atualizacao');
let updateInfo = null;
let updating = false;

function parseVersion(v) {
  const m = /(\d+)\.(\d+)\.(\d+)/.exec(String(v || ''));
  return m ? m.slice(1).map(Number) : null;
}
function compareVersions(a, b) {
  if (!a || !b) return 0;
  for (let i = 0; i < 3; i++) if (a[i] !== b[i]) return a[i] - b[i];
  return 0;
}

async function checkUpdate() {
  // Devolve { status: 'new' | 'current' | 'error' | 'off', version?, error? }
  // (o botão "Procurar agora" das Configurações mostra isso).
  if (updating) return { status: 'new', version: updateInfo && updateInfo.version };
  if (!app.isPackaged && !process.env.TELA_UPDATE_TEST) return { status: 'off' };
  try {
    const res = await net.fetch(UPDATE_API, { headers: { 'User-Agent': 'Tela', Accept: 'application/vnd.github+json' } });
    if (!res.ok) { log(`atualização: GitHub respondeu ${res.status}`); return { status: 'error', error: `o GitHub respondeu ${res.status}` }; }
    const r = await res.json();
    const version = String(r.tag_name || '').replace(/^v/, '');
    const asset = (r.assets || []).find((a) => a.name === 'Tela.exe');
    const mine = process.env.TELA_UPDATE_TEST || app.getVersion(); // teste: fingir ser uma versão antiga
    if (!asset || compareVersions(parseVersion(version), parseVersion(mine)) <= 0) return { status: 'current', version: mine };
    if (!updateInfo || updateInfo.version !== version) log(`atualização: Tela ${version} disponível (esta é ${mine})`);
    updateInfo = { version, url: asset.browser_download_url, size: asset.size || 0, digest: asset.digest || '' };
    send('update', { version });
    return { status: 'new', version };
  } catch (e) {
    log('atualização: não deu para verificar:', e.message);
    return { status: 'error', error: e.message };
  }
}

// De quanto em quanto tempo procurar (Configurações): horas; 0 = só ao abrir o
// Tela; -1 = nunca (só pelo botão "Procurar agora"). Padrão: 6 h.
const UPDATE_HOURS = [-1, 0, 1, 3, 6, 12, 24];
const updateHours = () => (UPDATE_HOURS.includes(config.updateHours) ? config.updateHours : 6);
let updateTimer = null;
function scheduleUpdates() {
  clearInterval(updateTimer);
  updateTimer = updateHours() > 0 ? setInterval(checkUpdate, updateHours() * 3600 * 1000) : null;
}
ipcMain.handle('update:check', () => checkUpdate());
ipcMain.handle('app:version', () => app.getVersion());

async function downloadUpdate(info, file) {
  const res = await net.fetch(info.url, { headers: { 'User-Agent': 'Tela' } });
  if (!res.ok || !res.body) throw new Error(`download respondeu ${res.status}`);
  const total = info.size || Number(res.headers.get('content-length')) || 0;
  const tmp = file + '.baixando';
  const out = fs.createWriteStream(tmp);
  const hash = crypto.createHash('sha256');
  let got = 0;
  let lastSent = 0;
  try {
    const reader = res.body.getReader();
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      got += value.length;
      hash.update(value);
      if (!out.write(value)) await new Promise((r) => out.once('drain', r));
      if (Date.now() - lastSent > 250) { lastSent = Date.now(); send('update-progress', { got, total }); }
    }
  } finally {
    await new Promise((r) => out.end(r));
  }
  if (total && got !== total) throw new Error(`veio incompleto (${got} de ${total} bytes)`);
  if (info.digest.startsWith('sha256:') && hash.digest('hex') !== info.digest.slice(7).toLowerCase()) {
    throw new Error('o arquivo baixado não confere com o do GitHub');
  }
  fs.renameSync(tmp, file);
}

ipcMain.handle('update:get', () => (updateInfo ? { version: updateInfo.version } : null));
ipcMain.handle('update:install', async () => {
  if (!updateInfo || updating) return false;
  updating = true;
  const info = updateInfo;
  const file = path.join(updateDir(), `Tela-${info.version}.exe`);
  try {
    fs.mkdirSync(updateDir(), { recursive: true });
    log(`atualização: baixando Tela ${info.version}`);
    await downloadUpdate(info, file);
  } catch (e) {
    updating = false;
    try { fs.rmSync(file + '.baixando', { force: true }); } catch {}
    log('atualização: falhou:', e.message);
    send('update-progress', { error: e.message });
    return false;
  }
  // Quando este Tela terminar de fechar, o Electron abre o Tela.exe baixado; a
  // versão nova, já aberta, copia a si mesma por cima do Tela.exe que a pessoa
  // usa (--tela-replace, ver finishUpdate).
  const target = launcherPath && fs.existsSync(launcherPath) ? launcherPath : null;
  log(`atualização: pronto, reabrindo como ${info.version}${target ? ` (vai trocar ${target})` : ' (sem o caminho do Tela.exe original: fica no baixado)'}`);
  app.relaunch({ execPath: file, args: target ? [`--tela-replace=${target}`] : [] });
  send('update-progress', { done: true });
  setTimeout(() => app.quit(), 300);
  return true;
});

// Aberto pela atualização: este Tela veio do arquivo baixado (launcherPath) e
// troca o Tela.exe antigo por ele. O antigo já fechou; tenta por um minuto caso o
// Windows ainda esteja soltando o arquivo ou a pessoa tenha clicado nele de novo.
function finishUpdate() {
  const a = process.argv.find((x) => /^"?--tela-replace=/.test(x));
  if (!a || !launcherPath) return;
  const target = a.replace(/^"?--tela-replace=/, '').replace(/"$/, '');
  const src = launcherPath;
  if (path.resolve(src).toLowerCase() === path.resolve(target).toLowerCase()) return;
  let tries = 0;
  const attempt = () => fs.promises.copyFile(src, target).then(() => {
    launcherPath = target;
    config.launcherPath = target;
    saveConfig();
    log(`atualização: ${target} agora é o Tela ${app.getVersion()}`);
    ensureStartMenu();
    fs.promises.rm(updateDir(), { recursive: true, force: true }).catch(() => {});
  }, (e) => {
    if (++tries < 60) setTimeout(attempt, 1000);
    else log(`atualização: não deu para trocar ${target} (${e.message}); este Tela continua em ${src}`);
  });
  attempt();
}

// ---------- Menu Iniciar ----------
// O Tela é um .exe solto, e a pesquisa do Windows (tecla Windows + digitar) só
// acha programas com atalho no Menu Iniciar. Cria o atalho ao abrir e o corrige
// se o Tela.exe mudar de pasta. Se a pessoa apagar o atalho, não volta.
function ensureStartMenu() {
  if (!app.isPackaged || !launcherPath || !fs.existsSync(launcherPath)) return;
  const target = path.resolve(launcherPath);
  const inside = (dir) => target.toLowerCase().startsWith(path.resolve(dir).toLowerCase() + path.sep);
  // Baixado da atualização ou aberto de dentro de um .zip: esse arquivo some depois.
  if (inside(updateDir()) || inside(app.getPath('temp'))) return;
  const same = (p) => !!p && path.resolve(p).toLowerCase() === target.toLowerCase();
  const lnk = path.join(app.getPath('appData'), 'Microsoft', 'Windows', 'Start Menu', 'Programs', 'Tela.lnk');
  try {
    if (fs.existsSync(lnk)) {
      let current = null;
      try { current = shell.readShortcutLink(lnk).target; } catch {}
      if (same(current)) {
        if (!same(config.startMenuTarget)) { config.startMenuTarget = target; saveConfig(); }
        return;
      }
    } else if (same(config.startMenuTarget)) return; // a pessoa apagou
    fs.mkdirSync(path.dirname(lnk), { recursive: true });
    const ok = shell.writeShortcutLink(lnk, 'create', {
      target, cwd: path.dirname(target), description: 'Compartilhar a tela com os amigos',
    });
    if (!ok) { log('Menu Iniciar: não deu para criar o atalho'); return; }
    config.startMenuTarget = target;
    saveConfig();
    log(`Menu Iniciar: atalho criado para ${target}`);
  } catch (e) { log('Menu Iniciar: não deu para criar o atalho:', e.message); }
}

// ---------- IPC ----------
ipcMain.handle('config:get', () => config);
ipcMain.handle('encoder:get', async () => { if (probeDone) await probeDone; return { hardware: config.hardware }; });
ipcMain.handle('config:set', (_e, patch) => {
  const peersChanged = patch.peers && JSON.stringify(patch.peers) !== JSON.stringify(config.peers);
  if (patch.theme && !Object.hasOwn(THEMES, patch.theme)) delete patch.theme;
  if ('customTheme' in patch) patch.customTheme = CustomTheme.normalize(patch.customTheme);
  config = { ...config, ...patch };
  saveConfig();
  if (peersChanged) startDiscover();
  if ('name' in patch) phoneInit();
  if (patch.theme || patch.customTheme) applyThemeToWindow();
  if (patch.hotkeys) registerGlobalHotkeys();
  if ('updateHours' in patch) { log(`configuração: procurar atualização ${updateHours() > 0 ? `a cada ${updateHours()} h` : updateHours() === 0 ? 'só ao abrir' : 'nunca'}`); scheduleUpdates(); }
  return config;
});
ipcMain.handle('hotkeys:status', () => hotkeyStatus);
// Reabrir o Tela (para valer uma opção que o Chromium só lê ao abrir).
ipcMain.handle('app:relaunch', () => {
  log('reabrindo o Tela a pedido (configuração nova)');
  stopBroadcast();
  app.relaunch();
  helpersGone().then(() => app.exit(0));
  return true;
});
// Enquanto a pessoa grava um atalho novo, os globais ficam desligados (senão o
// Windows "engole" a combinação antes de a página ver).
ipcMain.handle('hotkeys:pause', (_e, paused) => {
  if (paused) globalShortcut.unregisterAll(); else registerGlobalHotkeys();
  return true;
});
// Trocar resolução/FPS durante a transmissão, sem parar.
ipcMain.handle('broadcast:quality', (_e, q) => {
  const res = Number(q && q.res);
  const fps = Number(q && q.fps);
  if (!broadcast || ![0, 720, 1080, 1440, 2160].includes(res) || ![15, 30, 60, 120].includes(fps)) return false;
  broadcast.stdin.write(JSON.stringify({ cmd: 'quality', res, fps }) + '\n');
  if (liveOpts) liveOpts = { ...liveOpts, res, fps }; // vale também se a transmissão reiniciar sozinha
  config.res = res;
  config.fps = fps;
  saveConfig();
  broadcastInfo = { ...broadcastInfo, res, fps, reduced: false, reason: '' };
  send('broadcast', broadcastInfo);
  log(`qualidade trocada durante a transmissão: ${res || 'fonte'}p ${fps} fps`);
  return true;
});
ipcMain.handle('broadcast:pointing', (_e, on) => {
  config.allowPoint = !!on;
  saveConfig();
  if (broadcast) broadcast.stdin.write(JSON.stringify({ cmd: 'point', on: !!on }) + '\n');
  if (!on) closePointers();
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
// Fechou a janela flutuante ainda assistindo: a transmissão volta para a janela
// grande, mesmo que ela estivesse minimizada ou só perto do relógio.
ipcMain.handle('window:show', () => {
  const was = !win || win.isDestroyed() ? 'sem janela' : win.isMinimized() ? 'minimizada' : !win.isVisible() ? 'na bandeja' : 'aberta';
  showWindow();
  log(`janela flutuante fechada: abrindo a janela do Tela (estava ${was})`);
  return true;
});
ipcMain.handle('logs:open', () => shell.openPath(app.getPath('logs')));
// "Salvar relatório": o fim do registro num arquivo na Área de Trabalho, pronto
// para arrastar para uma conversa (texto longo demais para colar no chat).
ipcMain.handle('logs:report', () => {
  const read = (f) => { try { return fs.readFileSync(f, 'utf8').split('\n').filter(Boolean); } catch { return []; } };
  let lines = read(logFile());
  if (lines.length < 3000) lines = read(path.join(app.getPath('logs'), 'tela-antigo.log')).concat(lines);
  // Linhas iguais seguidas (ex.: o mesmo erro a cada 4 s por horas) viram uma só.
  const collapse = (ls) => {
    const out = [];
    let last = null, n = 0, lastLine = '';
    const flush = () => { if (n > 1) out.push(`    … repetido mais ${n - 1} vez(es), até ${lastLine.slice(1, 24)}`); };
    for (const l of ls) {
      const body = l.replace(/^\[[^\]]*\]\s*/, '').replace(/\d{2}:\d{2}:\d{2}\.\d+ /, '');
      if (body === last) { n++; lastLine = l; continue; }
      flush();
      out.push(l);
      last = body; n = 1; lastLine = l;
    }
    flush();
    return out;
  };
  lines = collapse(lines).slice(-3000);
  // Os resumos e erros do registro inteiro vêm primeiro (são o mais útil).
  const key = lines.filter((l) => /RESUMO|ATENÇÃO|erro|=====|sem parar|segurando o vídeo|ping voltou|descoberta:|busca "ao vivo agora"|celular|versão (leve|normal)/.test(l));
  const head = [
    `Relatório do Tela ${app.getVersion()} — ${new Date().toLocaleString('pt-BR')}`,
    `Windows ${os.release()} · ${os.cpus()[0] ? os.cpus()[0].model.trim() : '?'} (${os.cpus().length} núcleos) · ${Math.round(os.totalmem() / 2 ** 30)} GB`,
    `encoder: ${config.encoder || 'nenhum'} (hardware: ${config.hardware})`,
    '', '--- resumos e erros ---', ...key, '', '--- registro completo (fim) ---',
  ];
  const file = path.join(app.getPath('desktop'), 'Relatório do Tela.txt');
  try {
    fs.writeFileSync(file, '﻿' + head.concat(lines).join('\r\n'), 'utf8');
  } catch (e) {
    log('não deu para salvar o relatório:', e.message);
    clipboard.writeText(head.concat(lines.slice(-200)).join('\n'));
    return 'copied';
  }
  log('relatório salvo:', file);
  shell.showItemInFolder(file);
  return 'saved';
});
ipcMain.on('log', (_e, msg) => log('espectador:', msg));

// ---------- Janela ----------
function createWindow() {
  win = new BrowserWindow({
    width: 1200,
    height: 760,
    minWidth: 820,
    minHeight: 520,
    backgroundColor: themeColors().bg,
    title: 'Tela',
    icon: path.join(__dirname, '..', 'build', 'icon.png'),
    titleBarStyle: 'hidden',
    titleBarOverlay: { color: themeColors().bar, symbolColor: themeColors().symbols, height: 32 },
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
  win.on('closed', closePointers); // senão as janelinhas escondidas seguram o app aberto
  win.on('enter-full-screen', () => send('fullscreen', true));
  win.on('leave-full-screen', () => send('fullscreen', false));
  // X da janela: continua rodando na bandeja (perto do relógio), como o Discord.
  win.on('close', (e) => {
    if (quitting || !config.closeToTray || !tray) return;
    e.preventDefault();
    if (win.isFullScreen()) win.setFullScreen(false);
    win.hide();
    log('janela fechada: continua na bandeja');
    if (!config.trayHintShown) {
      config.trayHintShown = true;
      saveConfig();
      balloonWatchId = null; // este aviso não abre transmissão nenhuma
      tray.displayBalloon({
        iconType: 'info',
        title: 'O Tela continua aberto',
        content: broadcast
          ? 'Sua transmissão continua. Clique no ícone do Tela aqui perto do relógio para abrir de novo.'
          : 'Ele fica aqui perto do relógio. Clique no ícone para abrir de novo.',
      });
    }
  });
  // Janela flutuante: a página abre (window.open 'tela-pip') e coloca o vídeo
  // nela; aqui ela vira uma janela sem moldura, sempre por cima, que dá para
  // arrastar e redimensionar por qualquer canto. Qualquer outra abertura é negada.
  win.webContents.setWindowOpenHandler(({ frameName }) => (frameName === 'tela-pip'
    ? { action: 'allow', overrideBrowserWindowOptions: pipWindowOptions() }
    : { action: 'deny' }));
  win.webContents.on('did-create-window', (child, { frameName }) => { if (frameName === 'tela-pip') setupPipWindow(child); });
  if (process.env.TELA_DEVTOOLS) win.webContents.openDevTools({ mode: 'detach' });
  if (!app.isPackaged && process.env.TELA_SHOT) devScreenshots();
}

// ---------- Apontar na tela ----------
// Alguém que assiste clicou no vídeo: marca o lugar na tela de quem transmite.
// Uma janelinha por pessoa, por cima de tudo, que não pega clique nem foco (não
// tira ninguém do jogo) e não aparece na captura (os outros espectadores recebem
// o ponto direto do helper, sem o atraso do vídeo).
const POINTER = { width: 240, height: 130, ms: 2500, max: 6 };
const pointers = new Map(); // nome -> { win, timer }
function showPointer({ name, x, y }) {
  const who = name || 'Alguém';
  let p = pointers.get(who);
  if (!p) {
    if (pointers.size >= POINTER.max) return;
    const w = new BrowserWindow({
      width: POINTER.width, height: POINTER.height, show: false, frame: false, transparent: true, hasShadow: false,
      resizable: false, focusable: false, skipTaskbar: true, title: 'Tela',
      webPreferences: { sandbox: true, contextIsolation: true, nodeIntegration: false },
    });
    w.setAlwaysOnTop(true, 'screen-saver');
    w.setIgnoreMouseEvents(true);
    w.setContentProtection(true);
    w.on('closed', () => { if (pointers.get(who) === p) pointers.delete(who); });
    p = { win: w, ready: w.loadFile(path.join(__dirname, 'renderer', 'apontar.html')), timer: null };
    pointers.set(who, p);
    log(`${who} apontou na tela`);
  }
  const at = screen.screenToDipPoint({ x, y });
  p.win.setBounds({ x: Math.round(at.x - POINTER.width / 2), y: Math.round(at.y - POINTER.height / 2), width: POINTER.width, height: POINTER.height });
  p.ready.then(() => {
    if (p.win.isDestroyed()) return;
    p.win.webContents.executeJavaScript(`mark(${JSON.stringify(who)})`).catch(() => {});
    p.win.showInactive();
    clearTimeout(p.timer);
    p.timer = setTimeout(() => { if (!p.win.isDestroyed()) p.win.hide(); }, POINTER.ms);
  }).catch(() => {});
}
function closePointers() {
  for (const p of pointers.values()) { clearTimeout(p.timer); if (!p.win.isDestroyed()) p.win.destroy(); }
  pointers.clear();
}

// ---------- Janela flutuante ----------
let pipWin = null;
function pipWindowOptions() {
  // Volta onde a pessoa deixou (se ainda couber numa tela); senão, canto de baixo à direita.
  let b = config.pipBounds;
  const fits = b && screen.getAllDisplays().some((d) => {
    const a = d.workArea;
    return b.x >= a.x - 50 && b.y >= a.y - 50 && b.x + b.width <= a.x + a.width + 50 && b.y + b.height <= a.y + a.height + 50;
  });
  if (!fits) {
    const a = screen.getPrimaryDisplay().workArea;
    b = { width: 480, height: 270 };
    b.x = a.x + a.width - b.width - 24;
    b.y = a.y + a.height - b.height - 24;
  }
  return {
    ...b, minWidth: 240, minHeight: 135, frame: false, resizable: true, alwaysOnTop: true,
    skipTaskbar: true, minimizable: false, maximizable: false, fullscreenable: false,
    backgroundColor: '#000000', title: 'Tela — janela flutuante', show: false,
  };
}
function setupPipWindow(child) {
  pipWin = child;
  pipRatio = 16 / 9;
  child.setMenu(null);
  child.setAlwaysOnTop(true, 'screen-saver'); // por cima até de jogo em tela cheia sem bordas
  child.setAspectRatio(pipRatio);
  child.showInactive(); // não tira o foco do jogo
  const remember = () => { if (!child.isDestroyed()) { config.pipBounds = child.getBounds(); saveConfig(); } };
  child.on('moved', remember);
  child.on('resized', remember);
  child.on('closed', () => {
    if (pipWin === child) pipWin = null;
    send('pip-closed');
  });
  log('janela flutuante aberta', JSON.stringify(child.getBounds()));
}
// Proporção do vídeo (só formatos de tela de verdade: de 4:3 a ultrawide).
let pipRatio = 0;
ipcMain.on('pip:aspect', (_e, r) => {
  if (!pipWin || pipWin.isDestroyed() || !(r >= 1.3 && r <= 2.5) || Math.abs(r - pipRatio) < 0.01) return;
  pipRatio = r;
  pipWin.setAspectRatio(r);
  log(`janela flutuante: proporção ${r.toFixed(2)}`);
});

function applyThemeToWindow() {
  if (!win || win.isDestroyed()) return;
  const c = themeColors();
  win.setBackgroundColor(c.bg);
  try { win.setTitleBarOverlay({ color: c.bar, symbolColor: c.symbols, height: 32 }); } catch {}
}

// ---------- Bandeja (ícone perto do relógio) ----------
let tray = null;
let lastTrayLabels = [];
let lastTrayTip = '';
let quitting = false;
let quitReady = false;
app.on('before-quit', (e) => {
  quitting = true;
  if (quitReady || (!broadcast && !stoppingHelpers.size)) return;
  // Transmitindo: para primeiro e só fecha depois que o helper avisou quem assiste.
  e.preventDefault();
  log('fechando o Tela: encerrando a transmissão antes');
  stopBroadcast();
  helpersGone().then(() => { quitReady = true; app.quit(); });
});

function createTray() {
  // A bandeja usa 16 px (zoom 100%), 24 px (150%) ou 32 px (200%): entrega as três
  // versões já reduzidas com boa qualidade, em vez de deixar o Windows reduzir 256 px.
  const base = nativeImage.createFromPath(path.join(__dirname, '..', 'build', 'icon.png'));
  const image = nativeImage.createEmpty();
  for (const [scaleFactor, px] of [[1, 16], [1.5, 24], [2, 32]]) {
    image.addRepresentation({ scaleFactor, buffer: base.resize({ width: px, height: px, quality: 'best' }).toPNG() });
  }
  tray = new Tray(image);
  log('bandeja: ícone criado', JSON.stringify(image.getSize()));
  tray.on('click', showWindow);
  tray.on('double-click', showWindow);
  tray.on('balloon-click', () => {
    showWindow();
    // Clicou no aviso "Fulano está ao vivo": já abre a transmissão.
    if (balloonWatchId) { send('watch-request', balloonWatchId); balloonWatchId = null; }
  });
  updateTray();
}

// ---------- Aviso "Fulano está ao vivo" ----------
// Quando aparece na lista uma transmissão nova (não a sua), mostra um aviso do
// Windows perto do relógio; clicar nele abre o Tela já assistindo. Quem já
// estava ao vivo quando o Tela abriu não gera aviso (só as que começam depois).
let balloonWatchId = null;
const liveSeen = new Map(); // id da transmissão -> última vez que apareceu na lista
const notifyFrom = Date.now() + 15000;
let balloonIcon = null;
function checkNewLive(list) {
  const now = Date.now();
  for (const a of list) {
    if (a.self) continue;
    const isNew = !liveSeen.has(a.id);
    liveSeen.set(a.id, now);
    if (!isNew || now < notifyFrom || config.notifyLive === false) continue;
    log(`aviso: ${a.name} entrou ao vivo (${a.title})`);
    if (!tray || tray.isDestroyed()) continue;
    if (!balloonIcon) balloonIcon = nativeImage.createFromPath(path.join(__dirname, '..', 'build', 'icon.png')).resize({ width: 64, height: 64, quality: 'best' });
    balloonWatchId = a.id;
    tray.displayBalloon({
      icon: balloonIcon, largeIcon: true,
      title: `${a.name} está ao vivo`,
      content: `${a.title || 'Transmitindo'} · clique para assistir`,
    });
  }
  // Esquece quem sumiu há mais de 10 min (se voltar depois, avisa de novo).
  for (const [id, t] of liveSeen) if (now - t > 10 * 60 * 1000) liveSeen.delete(id);
}

function updateTray() {
  if (!tray || tray.isDestroyed()) return;
  const b = broadcastInfo;
  const live = b && !b.ended && !b.starting;
  let status = null;
  if (live) {
    const who = b.viewers === 1 ? '1 pessoa assistindo' : `${b.viewers || 0} pessoas assistindo`;
    status = `Ao vivo: ${b.title} (${who})`;
  }
  lastTrayTip = status ? `Tela — ${status}` : 'Tela';
  tray.setToolTip(lastTrayTip);
  const items = [{ label: 'Abrir o Tela', click: showWindow }];
  if (status) {
    items.push({ type: 'separator' }, { label: status.length > 60 ? status.slice(0, 57) + '…' : status, enabled: false },
      { label: 'Parar transmissão', click: () => stopBroadcast() });
  }
  items.push({ type: 'separator' }, { label: 'Sair do Tela', click: () => app.quit() });
  lastTrayLabels = items.map((i) => i.label || '---');
  tray.setContextMenu(Menu.buildFromTemplate(items));
}

// Só em desenvolvimento: executa passos de JS na página e tira prints, para testes.
// TELA_SHOT=pasta  TELA_STEPS='[{"js":"...","wait":1500,"shot":"nome"}]'
function devScreenshots() {
  const dir = process.env.TELA_SHOT;
  const steps = JSON.parse(process.env.TELA_STEPS || '[{"wait":2500,"shot":"home"}]');
  win.webContents.once('did-finish-load', async () => {
    for (const s of steps) {
      if (s.js) {
        try { const r = await win.webContents.executeJavaScript(s.js, !!s.gesture); if (r !== undefined) log('step', JSON.stringify(r)); }
        catch (e) { log('step erro', e.message); }
      }
      if (s.main === 'close') win.close(); // mesmo caminho do X da janela
      if (s.main === 'visible') log('step', JSON.stringify({ visivel: win.isVisible(), minimizada: win.isMinimized() }));
      if (s.main === 'show') showWindow();
      if (s.main === 'hotkey') runHotkey(s.action); // mesmo caminho do atalho global
      if (s.main === 'minimize') win.minimize();
      if (s.main === 'quit') { log('step quit'); app.quit(); } // como "Sair do Tela" na bandeja
      if (s.main === 'balloonclick' && tray) { log('step clique no aviso', balloonWatchId); tray.emit('balloon-click'); }
      if (s.main === 'pip') {
        const p = pipWin && !pipWin.isDestroyed() ? pipWin : null;
        log('step', JSON.stringify(p ? { pip: p.getBounds(), visivel: p.isVisible(), porCima: p.isAlwaysOnTop(), foco: p.isFocused() } : { pip: null }));
        if (p && s.size) p.setSize(s.size[0], s.size[1]);
      }
      if (s.pipshot && pipWin && !pipWin.isDestroyed()) {
        const img = await pipWin.webContents.capturePage();
        fs.writeFileSync(path.join(dir, s.pipshot + '.png'), img.toPNG());
      }
      if (s.main === 'fakelive') { broadcastInfo = { title: 'Tela inteira', viewers: 2, live: true }; updateTray(); }
      if (s.main === 'fakestop') { broadcastInfo = null; updateTray(); }
      if (s.main === 'tray') log('step', JSON.stringify({ dica: lastTrayTip, menu: lastTrayLabels }));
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
  if (secondCopy) return;
  fs.mkdirSync(app.getPath('logs'), { recursive: true });
  // O registro não cresce para sempre: passou de 2 MB, vira tela-antigo.log.
  try { if (fs.statSync(logFile()).size > 2 * 2 ** 20) fs.renameSync(logFile(), path.join(app.getPath('logs'), 'tela-antigo.log')); } catch {}
  logStream = fs.createWriteStream(logFile(), { flags: 'a' });
  log(`===== Tela ${app.getVersion()} aberto · Windows ${os.release()} · ${os.cpus()[0] ? os.cpus()[0].model.trim() : '?'} (${os.cpus().length} núcleos) · ${Math.round(os.totalmem() / 2 ** 30)} GB`);
  app.getGPUInfo('complete').then((g) => {
    const devs = (g.gpuDevice || []).map((d) => `${d.deviceString || `${d.vendorId}:${d.deviceId}`}${d.driverVersion ? ' driver ' + d.driverVersion : ''}${d.active ? ' (ativa)' : ''}`);
    log('placa de vídeo:', devs.join(' | ') || 'desconhecida');
    // Se "decodificar vídeo" não estiver na placa, assistir pesa no processador
    // (e pode gerar pedidos de keyframe sem parar).
    const st = app.getGPUFeatureStatus();
    log(`aceleração: decodificar vídeo ${st.video_decode}${softwareDecode ? ' (desligado nas Configurações: decodificando pelo processador)' : ''}, codificar vídeo ${st.video_encode}, gpu ${st.gpu_compositing}`);
  }).catch(() => {});
  screen.getAllDisplays().forEach((d, i) => log(`monitor ${i}: ${d.size.width}x${d.size.height} escala ${d.scaleFactor}`));
  loadConfig();
  useStableHelper();
  useStableFfmpeg();
  createWindow();
  createTray();
  registerGlobalHotkeys();
  startDiscover();
  startPhone();
  probeEncoder();
  startSysLoad();
  // Atualização automática: lembra de onde a pessoa abre o Tela.exe (se um dia
  // abrir sem passar pelo lançador, ainda dá para trocar o arquivo certo).
  if (launcherPath) {
    if (config.launcherPath !== launcherPath) { config.launcherPath = launcherPath; saveConfig(); }
  } else if (config.launcherPath) launcherPath = config.launcherPath;
  if (app.isPackaged || launcherPath) log(`aberto de: ${launcherPath || '(desconhecido)'}`);
  const fromUpdate = launcherPath && path.resolve(launcherPath).toLowerCase().startsWith(updateDir().toLowerCase());
  if (process.argv.some((x) => /^"?--tela-replace=/.test(x))) finishUpdate();
  else if (!fromUpdate) fs.promises.rm(updateDir(), { recursive: true, force: true }).catch(() => {});
  ensureStartMenu();
  if (updateHours() !== -1) setTimeout(checkUpdate, 8000);
  scheduleUpdates();
});

app.on('window-all-closed', () => {
  stopBroadcast();
  stopDiscover();
  stopPhone();
  app.quit();
});

app.on('will-quit', () => {
  globalShortcut.unregisterAll();
  stopBroadcast();
  stopDiscover();
  stopPhone();
  if (sysload) { try { sysload.stdin.end(); } catch {} }
  if (tray && !tray.isDestroyed()) tray.destroy();
});
