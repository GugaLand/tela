'use strict';
const $ = (sel) => document.querySelector(sel);
const $$ = (sel) => [...document.querySelectorAll(sel)];

const state = {
  config: null,
  live: [],
  broadcast: null,
  watching: null,
};

// ---------- utilidades ----------
const COLORS = ['#5865f2', '#3ba55c', '#faa61a', '#ed4245', '#eb459e', '#00a8fc', '#9b59b6', '#1abc9c'];
function colorFor(name) {
  let h = 0;
  for (const c of name || '?') h = (h * 31 + c.charCodeAt(0)) >>> 0;
  return COLORS[h % COLORS.length];
}
function setAvatar(el, name) {
  el.textContent = (name || '?').trim().charAt(0).toUpperCase();
  el.style.background = colorFor(name);
}
function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text != null) e.textContent = text;
  return e;
}
function show(id) { $('#' + id).hidden = false; }
function hide(id) { $('#' + id).hidden = true; }
$$('[data-close]').forEach((b) => b.addEventListener('click', () => hide(b.dataset.close)));

// ---------- nome ----------
function renderMe() {
  $('#me-name').textContent = state.config.name;
  setAvatar($('#me-avatar'), state.config.name);
}

// ---------- Ao vivo agora ----------
const EYE = '<svg viewBox="0 0 24 24"><path d="M12 5C6 5 2 12 2 12s4 7 10 7 10-7 10-7-4-7-10-7zm0 11a4 4 0 1 1 0-8 4 4 0 0 1 0 8z"/></svg>';

function renderLive() {
  const grid = $('#live-grid');
  grid.textContent = '';
  const others = state.live.filter((a) => !a.self);
  $('#live-empty').hidden = others.length > 0;
  for (const a of others) {
    const card = el('button', 'live-card');
    const prev = el('div', 'preview');
    const av = el('span', 'avatar');
    setAvatar(av, a.name);
    prev.append(av, el('span', 'live-badge', 'AO VIVO'));
    if (a.viewers > 0) {
      const w = el('span', 'watchers');
      w.innerHTML = EYE;
      w.append(String(a.viewers));
      prev.append(w);
    }
    prev.append(el('div', 'play', 'Assistir'));
    const meta = el('div', 'meta');
    meta.append(el('div', 'name', a.name), el('div', 'title', a.title));
    card.append(prev, meta);
    card.addEventListener('click', () => watch(a));
    grid.append(card);
  }
}

window.tela.onLive((list) => {
  state.live = list || [];
  renderLive();
  if (state.watching) {
    const cur = state.live.find((a) => a.id === state.watching.entry.id);
    if (cur) state.watching.entry = cur;
  }
});
window.tela.onNetwork((n) => { $('#net-warning').hidden = n.ok; });

// ---------- Transmitir: escolher tela/app ----------
const picker = { tab: 'windows', data: null, selected: null, timer: null, res: 1080, fps: 60 };

// Padrão: 1080p60 com encoder de hardware, 720p30 sem. A última escolha é lembrada.
async function initQuality() {
  const enc = await window.tela.getEncoder();
  const noHw = enc.hardware === false;
  picker.res = state.config.res ?? (noHw ? 720 : 1080);
  picker.fps = state.config.fps ?? (noHw ? 30 : 60);
  renderSeg();
}
function renderSeg() {
  $$('#seg-res button').forEach((b) => b.classList.toggle('on', Number(b.dataset.v) === picker.res));
  $$('#seg-fps button').forEach((b) => b.classList.toggle('on', Number(b.dataset.v) === picker.fps));
}
$$('#seg-res button').forEach((b) => b.addEventListener('click', () => { picker.res = Number(b.dataset.v); renderSeg(); }));
$$('#seg-fps button').forEach((b) => b.addEventListener('click', () => { picker.fps = Number(b.dataset.v); renderSeg(); }));

async function openPicker() {
  picker.selected = null;
  initQuality();
  $('#btn-golive').disabled = true;
  $('#source-grid').innerHTML = '<div class="source-loading">Carregando…</div>';
  show('picker');
  await refreshSources();
  clearInterval(picker.timer);
  picker.timer = setInterval(() => { if (!$('#picker').hidden) refreshSources(); else clearInterval(picker.timer); }, 4000);
}

async function refreshSources() {
  const [data, apps] = await Promise.all([window.tela.listSources(), window.tela.listAudioApps()]);
  picker.data = data;
  picker.audioApps = apps;
  renderSources();
  renderAudioApps();
}

// Lista "Som": apps tocando agora, cada um com a caixinha Excluir.
function renderAudioApps() {
  const list = $('#audio-list');
  list.textContent = '';
  const excluded = new Set(state.config.audioExclude || []);
  const apps = picker.audioApps || [];
  if (!apps.length) {
    list.append(el('div', 'audio-empty', 'Nenhum app tocando som agora. Os que começarem a tocar entram sozinhos.'));
    return;
  }
  for (const a of apps) {
    const row = el('div', 'audio-row' + (excluded.has(a.exe) ? ' excluded' : ''));
    if (a.icon) { const i = el('img'); i.src = a.icon; row.append(i); } else row.append(el('span', 'noicon'));
    row.append(el('span', 'an', a.name));
    const label = el('label');
    const cb = el('input');
    cb.type = 'checkbox';
    cb.checked = excluded.has(a.exe);
    cb.addEventListener('change', async () => {
      const set = new Set(state.config.audioExclude || []);
      if (cb.checked) set.add(a.exe); else set.delete(a.exe);
      state.config = await window.tela.setConfig({ audioExclude: [...set] });
      row.classList.toggle('excluded', cb.checked);
    });
    label.append(cb, document.createTextNode('Excluir'));
    row.append(label);
    list.append(row);
  }
}

function renderSources() {
  const grid = $('#source-grid');
  const list = picker.tab === 'screens' ? picker.data.screens : picker.data.windows;
  $('#source-hint').hidden = picker.tab !== 'screens';
  $('#audio-panel').hidden = picker.tab !== 'screens';
  $('#audio-app-hint').hidden = picker.tab !== 'windows';
  grid.textContent = '';
  if (!list.length) {
    grid.append(el('div', 'source-loading', picker.tab === 'screens' ? 'Nenhuma tela encontrada.' : 'Nenhum aplicativo aberto.'));
    return;
  }
  if (picker.selected && !list.some((s) => s.id === picker.selected.id)) {
    picker.selected = null;
    $('#btn-golive').disabled = true;
  }
  for (const s of list) {
    const b = el('button', 'source' + (picker.selected && picker.selected.id === s.id ? ' selected' : ''));
    const img = el('img', 'thumb');
    if (s.thumb) img.src = s.thumb;
    const label = el('div', 'label');
    if (s.icon) { const i = el('img'); i.src = s.icon; label.append(i); }
    label.append(el('span', null, s.name));
    b.title = s.name;
    b.append(img, label);
    b.addEventListener('click', () => {
      picker.selected = s;
      $$('.source').forEach((x) => x.classList.remove('selected'));
      b.classList.add('selected');
      $('#btn-golive').disabled = false;
    });
    b.addEventListener('dblclick', () => goLive());
    grid.append(b);
  }
}

$$('.tab').forEach((t) => t.addEventListener('click', () => {
  $$('.tab').forEach((x) => x.classList.toggle('active', x === t));
  picker.tab = t.dataset.tab;
  if (picker.data) renderSources();
}));

async function ensureFirewall() {
  if (await window.tela.firewallCheck()) return true;
  $('#firewall-error').hidden = true;
  show('firewall');
  return new Promise((resolve) => {
    const btn = $('#btn-firewall');
    const cancel = $('#firewall [data-close]');
    const done = (ok) => { btn.onclick = null; cancel.onclick = null; resolve(ok); };
    cancel.onclick = () => { hide('firewall'); done(false); };
    btn.onclick = async () => {
      btn.disabled = true;
      const ok = await window.tela.firewallSetup();
      btn.disabled = false;
      if (ok) { hide('firewall'); done(true); } else { $('#firewall-error').hidden = false; }
    };
  });
}

async function goLive() {
  const s = picker.selected;
  if (!s) return;
  hide('picker');
  if (!(await ensureFirewall())) return;
  const title = s.kind === 'screen' ? s.name : s.name.slice(0, 80);
  state.config = await window.tela.setConfig({ res: picker.res, fps: picker.fps });
  await window.tela.startBroadcast({ kind: s.kind, monitorIndex: s.monitorIndex, hwnd: s.hwnd, title, res: picker.res, fps: picker.fps });
}

$('#btn-go').addEventListener('click', openPicker);
$('#btn-golive').addEventListener('click', goLive);
$('#btn-stop').addEventListener('click', () => window.tela.stopBroadcast());

// ---------- Minha transmissão ----------
const ERRORS = {
  window_minimized: 'Essa janela está minimizada. Abra a janela e tente de novo.',
  window_gone: 'A janela que você estava transmitindo foi fechada.',
  no_zerotier: 'Não encontramos o ZeroTier. Abra o ZeroTier e tente de novo.',
  no_encoder: 'Não foi possível iniciar a transmissão neste computador.',
  network: 'Outro programa está usando a conexão do Tela. Feche outras cópias do Tela e tente de novo.',
  crashed: 'A transmissão parou inesperadamente.',
};

function renderBroadcast() {
  const b = state.broadcast;
  const live = b && !b.ended;
  $('#my-live').hidden = !live;
  $('#btn-go').hidden = !!live;
  $('#my-error').hidden = !(b && b.ended && b.error);
  if (b && b.ended && b.error) $('#my-error').textContent = ERRORS[b.error] || ERRORS.crashed;
  if (!live) return;
  $('#my-live-title').textContent = b.starting ? 'Iniciando…' : `Você está ao vivo: ${b.title}`;
  const sub = $('#my-live-sub');
  sub.classList.remove('warn');
  sub.textContent = b.starting ? 'Preparando a transmissão'
    : b.viewers === 0 ? 'Ninguém assistindo ainda'
    : b.viewers === 1 ? '1 pessoa assistindo' : `${b.viewers} pessoas assistindo`;
  const warn = $('#my-live-warn');
  warn.hidden = !(b.reduced && QUALITY_WARN[b.reason] && b.viewers > 0);
  if (!warn.hidden) warn.textContent = QUALITY_WARN[b.reason];
}

const QUALITY_WARN = {
  upload: 'Sua internet está no limite, a qualidade foi reduzida.',
  viewer: 'A internet de quem está assistindo está fraca, a qualidade foi reduzida.',
  pc: 'Seu computador está no limite, a qualidade foi reduzida.',
};

window.tela.onBroadcast((b) => { state.broadcast = b; renderBroadcast(); });

// ---------- Assistir ----------
const video = $('#video');

function watch(entry) {
  stopWatching();
  const w = { entry, ws: null, pc: null, closed: false, retries: 0, connected: false, blackChecks: 0 };
  state.watching = w;
  $('#watch-name').textContent = entry.name;
  $('#watch-title').textContent = entry.title;
  setAvatar($('#watch-avatar'), entry.name);
  $('#watch-hint').hidden = true;
  setStatus('Conectando…');
  show('watch');
  connect(w, 0);
  w.blackTimer = setInterval(() => checkBlack(w), 2000);
}

function setStatus(text, ended) {
  $('#watch-status-text').textContent = text || '';
  $('#watch-status').classList.toggle('active', !!text);
  $('#watch-status').classList.toggle('ended', !!ended);
}

function connect(w, ipIndex) {
  if (w.closed) return;
  const ips = w.entry.ips && w.entry.ips.length ? w.entry.ips : [w.entry.ip];
  const ip = ips[ipIndex % ips.length];
  const ws = new WebSocket(`ws://${ip}:${w.entry.port}/ws`);
  const pc = new RTCPeerConnection({ iceServers: [] });
  w.ws = ws; w.pc = pc;

  pc.ontrack = (e) => {
    // Vídeo e áudio chegam em "streams" separados: a imagem não espera o som.
    try { e.receiver.jitterBufferTarget = 0; } catch {}
    if (e.track.kind === 'video') video.srcObject = new MediaStream([e.track]);
    else audio.srcObject = new MediaStream([e.track]);
  };
  pc.onconnectionstatechange = () => {
    if (pc.connectionState === 'connected') { w.connected = true; w.retries = 0; }
    if (pc.connectionState === 'failed') ws.close();
  };
  video.onplaying = () => setStatus('');

  ws.onmessage = async (ev) => {
    const msg = JSON.parse(ev.data);
    if (msg.type === 'offer') {
      await pc.setRemoteDescription({ type: 'offer', sdp: msg.sdp });
      const answer = await pc.createAnswer();
      answer.sdp = wantStereo(answer.sdp);
      await pc.setLocalDescription(answer);
      ws.send(JSON.stringify({ type: 'answer', sdp: pc.localDescription.sdp }));
    }
  };
  ws.onclose = () => {
    pc.close();
    if (w.closed || w !== state.watching) return;
    const stillLive = state.live.some((a) => a.id === w.entry.id);
    w.retries++;
    if (!stillLive && w.retries > 2) {
      setStatus('A transmissão terminou.', true);
      video.srcObject = null;
      setTimeout(() => { if (state.watching === w) stopWatching(); }, 2500);
      return;
    }
    setStatus(w.connected ? 'Reconectando…' : 'Conectando…');
    setTimeout(() => connect(w, ipIndex + 1), 1500);
  };
}

// O Chrome só decodifica Opus em estéreo se a resposta pedir "stereo=1".
function wantStereo(sdp) {
  const m = sdp.match(/a=rtpmap:(\d+) opus\/48000\/2/i);
  if (!m) return sdp;
  const pt = m[1];
  return sdp.replace(new RegExp(`a=fmtp:${pt} ([^\r\n]*)`), (line, params) =>
    params.includes('stereo=1') ? line : `a=fmtp:${pt} ${params};stereo=1;sprop-stereo=1`);
}

// Volume e mudo (lembrados entre aberturas).
const audio = $('#audio');
const vol = $('#volume');
function applyVolume() {
  const v = Number(localStorage.getItem('volume') ?? 100);
  const muted = localStorage.getItem('muted') === '1';
  vol.value = v;
  audio.volume = v / 100;
  audio.muted = muted || v === 0;
  $('#watch').classList.toggle('muted', audio.muted);
}
vol.addEventListener('input', () => {
  localStorage.setItem('volume', vol.value);
  if (Number(vol.value) > 0) localStorage.setItem('muted', '0');
  applyVolume();
});
$('#btn-mute').addEventListener('click', () => {
  const muted = !audio.muted;
  localStorage.setItem('muted', muted ? '1' : '0');
  if (!muted && Number(vol.value) === 0) localStorage.setItem('volume', '50');
  applyVolume();
});
applyVolume();

function stopWatching() {
  const w = state.watching;
  if (!w) return;
  w.closed = true;
  clearInterval(w.blackTimer);
  try { w.ws && w.ws.close(); } catch {}
  try { w.pc && w.pc.close(); } catch {}
  video.srcObject = null;
  audio.srcObject = null;
  state.watching = null;
  hide('watch');
  window.tela.setFullscreen(false);
}

// Tela preta por muito tempo (comum em jogos em tela cheia exclusiva): mostra uma dica.
const probe = document.createElement('canvas');
probe.width = 32; probe.height = 18;
function checkBlack(w) {
  if (video.readyState < 2 || !video.videoWidth) return;
  const ctx = probe.getContext('2d', { willReadFrequently: true });
  ctx.drawImage(video, 0, 0, 32, 18);
  const d = ctx.getImageData(0, 0, 32, 18).data;
  let sum = 0;
  for (let i = 0; i < d.length; i += 4) sum += d[i] + d[i + 1] + d[i + 2];
  const black = sum / (d.length / 4) / 3 < 4;
  w.blackChecks = black ? w.blackChecks + 1 : 0;
  const hint = $('#watch-hint');
  if (w.blackChecks >= 3) {
    hint.textContent = `A tela está preta? Se ${w.entry.name} estiver num jogo, peça para colocar o jogo em "janela sem bordas".`;
    hint.hidden = false;
  } else if (!black) hint.hidden = true;
}

$('#btn-back').addEventListener('click', stopWatching);

// "Informações": FPS, resolução e ping (escondido por padrão).
let infoTimer = null;
let infoOpen = false;
$('#btn-info').addEventListener('click', () => {
  infoOpen = !infoOpen;
  $('#info-panel').hidden = !infoOpen;
  $('#btn-info').classList.toggle('on', infoOpen);
  clearInterval(infoTimer);
  if (infoOpen) { updateInfo(); infoTimer = setInterval(updateInfo, 1000); }
});
async function updateInfo() {
  const w = state.watching;
  if (!w || !w.pc) return;
  const stats = await w.pc.getStats();
  let fps = null, width = null, height = null, rtt = null, pairId = null;
  stats.forEach((r) => {
    if (r.type === 'inbound-rtp' && r.kind === 'video') {
      fps = r.framesPerSecond; width = r.frameWidth; height = r.frameHeight;
    }
    if (r.type === 'transport' && r.selectedCandidatePairId) pairId = r.selectedCandidatePairId;
  });
  stats.forEach((r) => {
    if (r.type === 'candidate-pair' && (r.id === pairId || (!pairId && r.nominated)) && r.currentRoundTripTime != null) rtt = r.currentRoundTripTime;
  });
  $('#info-fps').textContent = fps != null ? Math.round(fps) : '–';
  $('#info-res').textContent = width ? `${width} × ${height}` : '–';
  $('#info-ping').textContent = rtt != null ? `${Math.max(1, Math.round(rtt * 1000))} ms` : '–';
}

// tela cheia: botão, duplo clique e Esc
async function toggleFullscreen() {
  await window.tela.setFullscreen(!document.body.classList.contains('fullscreen'));
}
$('#btn-fullscreen').addEventListener('click', toggleFullscreen);
video.addEventListener('dblclick', toggleFullscreen);
window.tela.onFullscreen((on) => document.body.classList.toggle('fullscreen', on));
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') {
    if (document.body.classList.contains('fullscreen')) window.tela.setFullscreen(false);
    else if (state.watching) stopWatching();
    else $$('.modal-back').forEach((m) => { m.hidden = true; });
  }
  if ((e.key === 'f' || e.key === 'F') && state.watching && document.activeElement.tagName !== 'INPUT') toggleFullscreen();
  if ((e.key === 'm' || e.key === 'M') && state.watching && document.activeElement.tagName !== 'INPUT') $('#btn-mute').click();
});

// esconde os controles quando o mouse fica parado
let idleTimer = null;
$('#watch').addEventListener('mousemove', () => {
  $('#watch').classList.remove('idle');
  clearTimeout(idleTimer);
  idleTimer = setTimeout(() => $('#watch').classList.add('idle'), 2500);
});

// ---------- Configurações ----------
function openSettings() {
  $('#set-name').value = state.config.name;
  $('#set-peers').value = (state.config.peers || []).join('\n');
  show('settings');
  $('#set-name').focus();
}
$('#btn-settings').addEventListener('click', openSettings);
$('#me').addEventListener('click', openSettings);
$('#btn-logs').addEventListener('click', () => window.tela.openLogs());
$('#btn-save-settings').addEventListener('click', async () => {
  const name = $('#set-name').value.trim() || state.config.name;
  const peers = $('#set-peers').value.split(/[\s,;]+/).map((s) => s.trim()).filter((s) => /^\d{1,3}(\.\d{1,3}){3}$/.test(s));
  state.config = await window.tela.setConfig({ name, peers });
  renderMe();
  hide('settings');
});

// ---------- início ----------
(async () => {
  state.config = await window.tela.getConfig();
  renderMe();
  renderLive();
  state.broadcast = await window.tela.getBroadcast();
  renderBroadcast();
  $('#boot').classList.add('gone');
  setTimeout(() => $('#boot').remove(), 300);
})();
