'use strict';
const $ = (sel) => document.querySelector(sel);
const $$ = (sel) => [...document.querySelectorAll(sel)];

const state = {
  config: null,
  live: [],        // lista exibida (inclui quem você está assistindo)
  discovered: [],  // o que a descoberta respondeu de fato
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
$$('[data-close]').forEach((b) => b.addEventListener('click', () => {
  hide(b.dataset.close);
  if (b.dataset.close === 'settings' && typeof hkCapture !== 'undefined' && hkCapture) stopCapture();
}));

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
  const others = state.live.filter((a) => !a.self && !a.isSelf);
  const me = selfEntry();
  $('#live-empty').hidden = others.length > 0 || !!me;
  if (me) grid.append(buildSelfCard(me));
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
  state.discovered = list || [];
  // Atualiza os dados das transmissões que estão sendo assistidas.
  for (const s of sessions) {
    if (s.entry.isSelf) continue;
    const cur = state.discovered.find((a) => a.id === s.entry.id);
    if (cur) s.entry = cur;
  }
  refreshLive();
});

// Lista exibida = o que a descoberta respondeu + quem você está assistindo e
// está conectado (não some se uma resposta se perder com a conexão carregada).
// Recalculada também quando uma sessão conecta, cai, termina ou é fechada.
function refreshLive() {
  state.live = (state.discovered || []).slice();
  for (const s of sessions) {
    if (!s.entry.isSelf && !s.closed && !s.ended && s.pc && s.pc.connectionState === 'connected' && !state.live.some((a) => a.id === s.entry.id)) {
      state.live.push(s.entry);
    }
  }
  renderLive();
  if (isWatching()) renderAddButton();
}
window.tela.onNetwork((n) => { $('#net-warning').hidden = n.ok; });

// ---------- Transmitir: escolher tela/app ----------
const picker = { tab: 'windows', data: null, selected: null, timer: null, res: 1080, fps: 60 };

// Padrão: 1080p60 com encoder de hardware, 720p30 sem. A última escolha é lembrada.
// Opções: 30, 60 e 120 (o 15 saiu: estragava a imagem). Quem tinha 15 salvo vai para 30.
function fpsOption(f) {
  if (f == null) return null;
  return f <= 30 ? 30 : f <= 60 ? 60 : 120;
}

async function initQuality() {
  const enc = await window.tela.getEncoder();
  const noHw = enc.hardware === false;
  picker.res = state.config.res ?? (noHw ? 720 : 1080);
  picker.fps = fpsOption(state.config.fps) ?? (noHw ? 30 : 60);
  renderSeg();
}
function renderSeg() {
  $$('#seg-res button').forEach((b) => b.classList.toggle('on', Number(b.dataset.v) === picker.res));
  $$('#seg-fps button').forEach((b) => b.classList.toggle('on', Number(b.dataset.v) === picker.fps));
}
$$('#seg-res button').forEach((b) => b.addEventListener('click', () => { picker.res = Number(b.dataset.v); renderSeg(); }));
$$('#seg-fps button').forEach((b) => b.addEventListener('click', () => { picker.fps = Number(b.dataset.v); renderSeg(); }));

async function openPicker() {
  $('#pick-point').checked = state.config.allowPoint !== false;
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

// Apontar na tela: quem transmite escolhe antes de começar ou no meio.
async function setPointing(on) {
  state.config = await window.tela.setPointing(on);
  renderBroadcast();
}
$('#pick-point').addEventListener('change', () => setPointing($('#pick-point').checked));
$('#btn-allow-point').addEventListener('click', () => setPointing(state.config.allowPoint === false));
$('#btn-go').addEventListener('click', openPicker);
$('#btn-golive').addEventListener('click', goLive);
$('#btn-stop').addEventListener('click', () => window.tela.stopBroadcast());

// ---------- Qualidade durante a transmissão (sem parar) ----------
const lq = { res: 1080, fps: 60 };
function renderLq() {
  $$('#lq-res button').forEach((b) => b.classList.toggle('on', Number(b.dataset.v) === lq.res));
  $$('#lq-fps button').forEach((b) => b.classList.toggle('on', Number(b.dataset.v) === lq.fps));
}
$$('#lq-res button').forEach((b) => b.addEventListener('click', () => { lq.res = Number(b.dataset.v); renderLq(); }));
$$('#lq-fps button').forEach((b) => b.addEventListener('click', () => { lq.fps = Number(b.dataset.v); renderLq(); }));
$('#btn-live-quality').addEventListener('click', () => {
  const b = state.broadcast || {};
  lq.res = b.res ?? state.config.res ?? 1080;
  lq.fps = fpsOption(b.fps ?? state.config.fps) ?? 60;
  renderLq();
  show('live-quality');
});
$('#btn-lq-apply').addEventListener('click', async () => {
  hide('live-quality');
  await window.tela.setLiveQuality({ res: lq.res, fps: lq.fps });
});

// ---------- Minha transmissão ----------
const ERRORS = {
  window_minimized: 'Essa janela está minimizada. Abra a janela e tente de novo.',
  window_gone: 'A janela que você estava transmitindo foi fechada.',
  no_zerotier: 'Não encontramos o ZeroTier. Abra o ZeroTier e tente de novo.',
  no_encoder: 'Não foi possível iniciar a transmissão neste computador.',
  no_ffmpeg: 'Está faltando um arquivo do Tela. Clique com o botão direito no ícone do Tela perto do relógio, escolha "Sair do Tela" e abra de novo: ele se conserta sozinho.',
  no_monitor: 'Essa tela não foi encontrada. Escolha de novo o que transmitir.',
  network: 'Outro programa está usando a conexão do Tela. Feche outras cópias do Tela e tente de novo.',
  crashed: 'A transmissão parou inesperadamente.',
};

// ": Jona, Spaik e mais 2". Quem está no Tela antigo (antes do 2.0) não manda o nome.
function viewerNamesText(names) {
  if (!names || !names.length) return '';
  const known = names.filter(Boolean);
  const unknown = names.length - known.length;
  const shown = known.slice(0, 3);
  const rest = known.length - shown.length + unknown;
  if (!shown.length) return '';
  return `: ${shown.join(', ')}${rest ? ` e mais ${rest}` : ''}`;
}

function renderBroadcast() {
  const b = state.broadcast;
  const live = b && !b.ended;
  $('#my-live').hidden = !live;
  $('#btn-go').hidden = !!live;
  $('#my-error').hidden = !(b && b.ended && b.error);
  if (b && b.ended && b.error) $('#my-error-text').textContent = ERRORS[b.error] || ERRORS.crashed;
  if (!live) return;
  $('#my-live-title').textContent = b.starting ? 'Iniciando…' : `Você está ao vivo: ${b.title}`;
  const sub = $('#my-live-sub');
  sub.classList.remove('warn');
  sub.textContent = b.starting ? 'Preparando a transmissão'
    : b.viewers === 0 ? 'Ninguém assistindo ainda'
    : (b.viewers === 1 ? '1 pessoa assistindo' : `${b.viewers} pessoas assistindo`) + viewerNamesText(b.viewerNames);
  sub.title = (b.viewerNames || []).map((n) => n || 'alguém com o Tela antigo').join('\n');
  const canPoint = state.config && state.config.allowPoint !== false;
  $('#btn-allow-point').textContent = canPoint ? 'Apontar: ligado' : 'Apontar: desligado';
  $('#btn-allow-point').title = canPoint ? 'Quem assiste pode marcar um lugar na sua tela. Clique para desligar.' : 'Ninguém pode marcar nada na sua tela. Clique para ligar.';
  const warn = $('#my-live-warn');
  warn.hidden = !(b.reduced && QUALITY_WARN[b.reason] && b.viewers > 0);
  if (!warn.hidden) { warn.textContent = QUALITY_WARN[b.reason]; return; }
  // Só quem está com a internet ruim recebe menos; os outros continuam iguais.
  const light = b.viewerLight || [];
  if (!light.length || !b.viewers) return;
  const who = light.map((n) => n || 'Alguém');
  warn.hidden = false;
  warn.textContent = who.length === 1 ? `${who[0]} está com a internet fraca e recebe uma versão mais leve.`
    : `${who.slice(0, -1).join(', ')} e ${who[who.length - 1]} estão com a internet fraca e recebem uma versão mais leve.`;
}

const QUALITY_WARN = {
  upload: 'Sua internet está no limite, a qualidade foi reduzida.',
  viewer: 'A internet de quem está assistindo está fraca, a qualidade foi reduzida.',
  pc: 'Seu computador está no limite, a qualidade foi reduzida.',
};

window.tela.onBroadcast((b) => {
  state.broadcast = b;
  renderBroadcast();
  renderLive();
  updateSelfPreview();
});

// ---------- Ver a própria transmissão (como no Discord) ----------
// Quando você está ao vivo, aparece um cartão "Você" com uma prévia ao vivo do
// que seus amigos estão vendo (a transmissão de verdade, não uma cópia local).
// A conexão vai marcada como "prévia": não conta como espectador. Ela só roda
// com o Tela visível e fora da tela de assistir, para não gastar à toa.
function selfEntry() {
  const b = state.broadcast;
  if (!b || !b.live || b.ended || !b.ips || !b.ips.length || !b.port) return null;
  return { id: b.id, name: state.config ? state.config.name : 'Você', title: b.title, ip: b.ips[0], ips: b.ips,
    port: b.port, viewers: b.viewers || 0, isSelf: true };
}

const selfPrev = { ws: null, pc: null, key: null, retry: null, video: el('video') };
selfPrev.video.autoplay = true;
selfPrev.video.muted = true;
selfPrev.video.playsInline = true;
selfPrev.video.className = 'self-video';

function buildSelfCard(me) {
  const card = el('button', 'live-card self-card');
  const prev = el('div', 'preview');
  const av = el('span', 'avatar');
  setAvatar(av, me.name);
  prev.append(av, selfPrev.video, el('span', 'live-badge', 'AO VIVO'), el('span', 'self-badge', 'VOCÊ'));
  if (me.viewers > 0) {
    const w = el('span', 'watchers');
    w.innerHTML = EYE;
    w.append(String(me.viewers));
    prev.append(w);
  }
  prev.append(el('div', 'play', 'Ver sua transmissão'));
  const meta = el('div', 'meta');
  meta.append(el('div', 'name', 'Você'), el('div', 'title', me.title));
  card.append(prev, meta);
  card.addEventListener('click', () => { const e = selfEntry(); if (e) watch(e); });
  // o vídeo foi tirado do lugar ao redesenhar a lista: retoma a reprodução
  setTimeout(() => selfPrev.video.play().catch(() => {}), 0);
  return card;
}

function updateSelfPreview() {
  const e = selfEntry();
  const want = e && document.visibilityState === 'visible' && !isWatching();
  if (!want) { stopSelfPreview(); return; }
  const key = `${e.ip}:${e.port}:${e.id}`;
  if (selfPrev.ws && selfPrev.key === key) return;
  stopSelfPreview();
  selfPrev.key = key;
  const ws = new WebSocket(`ws://${e.ip}:${e.port}/ws?preview=1`);
  const pc = new RTCPeerConnection({ iceServers: [] });
  selfPrev.ws = ws;
  selfPrev.pc = pc;
  pc.ontrack = (ev) => {
    if (ev.track.kind === 'video') {
      selfPrev.video.srcObject = new MediaStream([ev.track]);
      selfPrev.video.play().catch(() => {});
    }
  };
  ws.onmessage = async (m) => {
    const msg = JSON.parse(m.data);
    if (msg.type !== 'offer') return;
    await pc.setRemoteDescription({ type: 'offer', sdp: msg.sdp });
    const answer = await pc.createAnswer();
    await pc.setLocalDescription(answer);
    ws.send(JSON.stringify({ type: 'answer', sdp: pc.localDescription.sdp }));
  };
  ws.onclose = () => {
    try { pc.close(); } catch {}
    if (selfPrev.ws !== ws) return; // já foi substituída/encerrada de propósito
    selfPrev.ws = selfPrev.pc = null;
    selfPrev.key = null;
    selfPrev.video.srcObject = null;
    clearTimeout(selfPrev.retry);
    selfPrev.retry = setTimeout(updateSelfPreview, 2000);
  };
}

function stopSelfPreview() {
  clearTimeout(selfPrev.retry);
  const { ws, pc } = selfPrev;
  selfPrev.ws = selfPrev.pc = null;
  selfPrev.key = null;
  try { ws && ws.close(); } catch {}
  try { pc && pc.close(); } catch {}
  selfPrev.video.srcObject = null;
}

document.addEventListener('visibilitychange', updateSelfPreview);

// ---------- Assistir (uma ou várias transmissões) ----------
// Cada transmissão assistida é uma "sessão" com o próprio quadro na grade.
// Só o áudio da sessão escolhida toca (clique no quadro para escolher).
const sessions = [];
let audioId = null;
const tilesEl = $('#tiles');

const SPEAKER = '<svg class="on" viewBox="0 0 24 24"><path d="M3 9v6h4l5 5V4L7 9H3zm13.5 3A4.5 4.5 0 0 0 14 8v8a4.5 4.5 0 0 0 2.5-4zM14 3.2v2.1a7 7 0 0 1 0 13.4v2.1a9 9 0 0 0 0-17.6z"/></svg>'
  + '<svg class="off" viewBox="0 0 24 24"><path d="M16.5 12A4.5 4.5 0 0 0 14 8v2.2l2.5 2.5V12zM19 12c0 .9-.2 1.8-.5 2.6l1.5 1.5A9 9 0 0 0 14 3.2v2.1A7 7 0 0 1 19 12zM4.3 3 3 4.3 7.7 9H3v6h4l5 5v-6.7l4.3 4.3c-.7.5-1.4.9-2.3 1.1v2.1a9 9 0 0 0 3.7-1.8L19.7 21 21 19.7 4.3 3zM12 4 9.9 6.1 12 8.2V4z"/></svg>';
const CLOSE = '<svg viewBox="0 0 24 24"><path d="M18.4 4.2 12 10.6 5.6 4.2 4.2 5.6 10.6 12l-6.4 6.4 1.4 1.4 6.4-6.4 6.4 6.4 1.4-1.4-6.4-6.4 6.4-6.4z"/></svg>';

function isWatching() { return sessions.length > 0; }

// Clicou numa transmissão na tela inicial: começa a assistir só ela.
function watch(entry) {
  stopWatching();
  show('watch');
  addSession(entry);
}

function buildTile(s) {
  const tile = el('div', 'tile');
  s.video = el('video'); s.video.autoplay = true; s.video.playsInline = true; s.video.muted = true;
  s.audio = el('audio'); s.audio.autoplay = true;
  s.status = el('div', 'tile-status active');
  s.status.append(el('div', 'spinner'), el('span', null, 'Conectando…'));
  s.hint = el('div', 'tile-hint'); s.hint.hidden = true;
  s.lightEl = el('div', 'tile-light', 'Conexão fraca: recebendo uma versão mais leve'); s.lightEl.hidden = true;

  const label = el('div', 'tile-label');
  const spk = el('span', 'tile-audio'); spk.innerHTML = SPEAKER; spk.title = 'Som desta transmissão';
  const av = el('span', 'avatar small'); setAvatar(av, s.entry.name);
  s.nameEl = el('span', 'tile-name', s.entry.name);
  s.titleEl = el('span', 'tile-title', s.entry.title);
  const close = el('button', 'tile-close'); close.innerHTML = CLOSE; close.title = 'Parar de assistir esta';
  close.addEventListener('click', (e) => { e.stopPropagation(); removeSession(s); });
  label.append(spk, av, s.nameEl, s.titleEl, close);

  s.info = el('div', 'tile-info'); s.info.hidden = !infoOpen;
  s.info.innerHTML = '<div><span>Quadros por segundo</span><b class="i-fps">–</b></div>'
    + '<div><span>Resolução</span><b class="i-res">–</b></div><div><span>Ping</span><b class="i-ping">–</b></div>';

  tile.append(s.video, s.audio, s.status, s.hint, s.lightEl, label, s.info);
  tile.addEventListener('click', (e) => { if (pointMode && s.canPoint) pointAt(s, e); else selectAudio(s); });
  tile.addEventListener('dblclick', () => { if (!pointMode) toggleFullscreen(); });
  s.video.addEventListener('playing', () => setTileStatus(s, ''));
  return tile;
}

// ---------- Apontar na tela de quem transmite ----------
let pointMode = false;
// Onde o vídeo aparece dentro do quadro (sobram faixas pretas nas bordas).
function videoBox(v) {
  const w = v.clientWidth, h = v.clientHeight;
  const k = Math.min(w / (v.videoWidth || w), h / (v.videoHeight || h));
  const bw = (v.videoWidth || w) * k, bh = (v.videoHeight || h) * k;
  return { x: (w - bw) / 2, y: (h - bh) / 2, w: bw, h: bh };
}
function drawMark(s, name, x, y) {
  const b = videoBox(s.video);
  const m = el('div', 'mark');
  m.append(el('i'), el('b', null, name));
  m.style.left = `${b.x + x * b.w}px`;
  m.style.top = `${b.y + y * b.h}px`;
  m.style.setProperty('--c', markColor(name));
  s.marks = (s.marks || []).filter((o) => { if (o.name === name) o.m.remove(); return o.name !== name && o.m.isConnected; });
  s.marks.push({ name, m });
  s.tile.append(m);
  setTimeout(() => m.remove(), 2400);
}
function pointAt(s, e) {
  const r = s.video.getBoundingClientRect();
  const b = videoBox(s.video);
  const x = (e.clientX - r.left - b.x) / b.w, y = (e.clientY - r.top - b.y) / b.h;
  if (x < 0 || x > 1 || y < 0 || y > 1 || !s.ws || s.ws.readyState !== WebSocket.OPEN) return;
  s.ws.send(JSON.stringify({ type: 'point', x, y }));
  drawMark(s, (state.config && state.config.name) || 'Você', x, y); // na hora, sem esperar ida e volta
}
// O botão só aparece se alguém que você assiste deixa apontar.
function renderPoint() {
  const can = sessions.some((s) => s.canPoint);
  if (!can) pointMode = false;
  $('#btn-point').hidden = !can;
  $('#btn-point').classList.toggle('on', pointMode);
  $('#watch').classList.toggle('pointing', pointMode);
  $('#point-hint').hidden = !pointMode;
}
function setPointMode(on) {
  if (pointMode === on) return;
  pointMode = on;
  $('#add-menu').hidden = true;
  renderPoint();
  showBars(); // as barras voltam na hora: é assim que se vê que saiu do modo
}
$('#btn-point').addEventListener('click', () => setPointMode(!pointMode));
// Apontando, as barras somem: o botão direito também sai, para quem só usa o mouse.
$('#watch').addEventListener('contextmenu', (e) => { if (pointMode) { e.preventDefault(); setPointMode(false); } });

function setTileStatus(s, text, ended) {
  s.status.querySelector('span').textContent = text || '';
  s.status.classList.toggle('active', !!text);
  s.status.classList.toggle('ended', !!ended);
}

function addSession(entry) {
  if (sessions.some((x) => x.entry.id === entry.id)) return;
  const s = { entry, ws: null, pc: null, closed: false, retries: 0, connected: false, blackChecks: 0,
    started: Date.now(), summary: { live: newSummaryPart(), idle: newSummaryPart() } };
  s.tile = buildTile(s);
  if (entry.isSelf) {
    s.tile.classList.add('self-tile');
    s.nameEl.textContent = 'Você';
    s.tile.querySelector('.tile-audio').title = 'O seu som fica mudo aqui (para você não se ouvir com atraso)';
  }
  sessions.push(s);
  tilesEl.append(s.tile);
  // O som vai para a transmissão de outra pessoa; a sua própria fica sempre muda.
  const current = sessions.find((x) => x.entry.id === audioId);
  if (!entry.isSelf && (!current || current.entry.isSelf)) audioId = entry.id;
  layout();
  applyVolume();
  connect(s, 0);
  s.blackTimer = setInterval(() => checkBlack(s), 2000);
  updateSelfPreview();
}

function removeSession(s) {
  const i = sessions.indexOf(s);
  if (i < 0) return;
  s.closed = true;
  clearInterval(s.blackTimer);
  logSummary(s);
  try { s.ws && s.ws.close(); } catch {}
  try { s.pc && s.pc.close(); } catch {}
  s.video.srcObject = null;
  s.audio.srcObject = null;
  s.tile.remove();
  sessions.splice(i, 1);
  renderPoint();
  refreshLive();
  if (audioId === s.entry.id) {
    const next = sessions.find((x) => !x.entry.isSelf);
    audioId = next ? next.entry.id : null;
  }
  updateSelfPreview();
  if (!sessions.length) {
    hide('watch');
    $('#add-menu').hidden = true;
    window.tela.setFullscreen(false);
    closePip();
    return;
  }
  layout();
  applyVolume();
  syncPip();
}

function stopWatching() {
  while (sessions.length) removeSession(sessions[sessions.length - 1]);
}

function selectAudio(s) {
  if (s.entry.isSelf) return; // o seu próprio som fica sempre mudo
  if (audioId === s.entry.id) return;
  audioId = s.entry.id;
  layout();
  applyVolume();
  syncPip();
}

// Grade: 1 = tela toda, 2 = lado a lado, 3–4 = 2×2, e assim por diante.
function layout() {
  const n = sessions.length;
  const cols = Math.ceil(Math.sqrt(n));
  const rows = Math.ceil(n / cols);
  tilesEl.style.gridTemplateColumns = `repeat(${cols}, 1fr)`;
  tilesEl.style.gridTemplateRows = `repeat(${rows}, 1fr)`;
  tilesEl.classList.toggle('single', n === 1);
  // Sobrou uma só: as barras passam a sumir enquanto aponta. Sai do modo, para
  // elas não desaparecerem sozinhas.
  if (n === 1 && $('#watch').classList.contains('multi')) setPointMode(false);
  $('#watch').classList.toggle('multi', n > 1);
  $('#watch-single').hidden = n !== 1;
  $('#watch-multi').hidden = n === 1;
  if (n === 1) {
    const e = sessions[0].entry;
    $('#watch-name').textContent = e.isSelf ? 'Você' : e.name;
    $('#watch-title').textContent = e.title;
    setAvatar($('#watch-avatar'), e.name);
  }
  for (const s of sessions) s.tile.classList.toggle('audio-on', s.entry.id === audioId);
  renderAddButton();
}

// "Assistir mais": outras transmissões ao vivo que ainda não estão na grade.
function othersLive() {
  const list = state.live.filter((a) => !a.self && !a.isSelf && !sessions.some((s) => s.entry.id === a.id));
  const me = selfEntry();
  if (me && !sessions.some((s) => s.entry.id === me.id)) list.unshift({ ...me, name: 'Você' });
  return list;
}
function renderAddButton() {
  const others = othersLive();
  $('#btn-add').disabled = others.length === 0;
  $('#btn-add').title = others.length ? 'Assistir mais alguém ao mesmo tempo' : 'Ninguém mais está ao vivo agora';
  if (!others.length) $('#add-menu').hidden = true;
  if (!$('#add-menu').hidden) renderAddMenu();
}
function renderAddMenu() {
  const menu = $('#add-menu');
  menu.textContent = '';
  for (const a of othersLive()) {
    const item = el('button', 'add-item');
    const av = el('span', 'avatar small'); setAvatar(av, a.name);
    const t = el('span', 'an');
    t.append(el('b', null, a.name), el('span', null, a.title));
    item.append(av, t);
    item.addEventListener('click', () => { menu.hidden = true; addSession(a); });
    menu.append(item);
  }
}
$('#btn-add').addEventListener('click', (e) => {
  e.stopPropagation();
  const menu = $('#add-menu');
  menu.hidden = !menu.hidden;
  if (!menu.hidden) renderAddMenu();
});
document.addEventListener('click', (e) => {
  if (!e.target.closest('.add-wrap')) $('#add-menu').hidden = true;
});

function connect(s, ipIndex) {
  if (s.closed) return;
  const ips = s.entry.ips && s.entry.ips.length ? s.entry.ips : [s.entry.ip];
  const ip = ips[ipIndex % ips.length];
  // O nome vai junto para quem transmite ver quem está assistindo (Tela 2.0+).
  const q = s.entry.isSelf ? '?preview=1' : `?name=${encodeURIComponent((state.config && state.config.name) || '')}`;
  const ws = new WebSocket(`ws://${ip}:${s.entry.port}/ws${q}`);
  const pc = new RTCPeerConnection({ iceServers: [] });
  s.ws = ws; s.pc = pc;

  pc.ontrack = (e) => {
    // Vídeo e áudio chegam em "streams" separados: a imagem não espera o som.
    // Mínimo possível (ou o que o ping alto pediu, se reconectou nessa situação).
    try { e.receiver.jitterBufferTarget = s.jbTarget || 0; } catch {}
    if (e.track.kind === 'video') { s.video.srcObject = new MediaStream([e.track]); syncPip(); }
    else s.audio.srcObject = new MediaStream([e.track]);
  };
  pc.onconnectionstatechange = () => {
    if (pc.connectionState === 'connected') { s.connected = true; s.retries = 0; }
    if (pc.connectionState === 'failed') ws.close();
    refreshLive();
  };
  ws.onmessage = async (ev) => {
    const msg = JSON.parse(ev.data);
    if (msg.type === 'end') { s.ended = true; refreshLive(); ws.close(); return; } // quem transmitia parou de propósito
    if (msg.type === 'pointing') { s.canPoint = msg.on === true; renderPoint(); return; }
    if (msg.type === 'point') { drawMark(s, msg.name || 'Alguém', msg.x, msg.y); return; }
    if (msg.type === 'lane') {
      s.lightEl.hidden = !msg.light;
      window.tela.log(`${s.entry.name}: agora na versão ${msg.light ? 'leve' : 'normal'}`);
      return;
    }
    if (msg.type === 'offer') {
      s.canPoint = msg.pointing === true && !s.entry.isSelf;
      s.lightEl.hidden = true;
      renderPoint();
      await pc.setRemoteDescription({ type: 'offer', sdp: msg.sdp });
      const answer = await pc.createAnswer();
      answer.sdp = wantStereo(answer.sdp);
      await pc.setLocalDescription(answer);
      ws.send(JSON.stringify({ type: 'answer', sdp: pc.localDescription.sdp }));
    }
  };
  let opened = false;
  ws.onopen = () => { opened = true; s.unreachable = 0; };
  // PC de quem transmitia desligado/sem rede: a conexão nem recusa, fica pendurada.
  setTimeout(() => { if (!opened && ws.readyState === WebSocket.CONNECTING) ws.close(); }, 5000);
  ws.onclose = () => {
    pc.close();
    if (s.closed) return;
    refreshLive();
    const stillLive = (state.discovered || []).some((a) => a.id === s.entry.id);
    s.retries++;
    // Nem abriu a conexão: o Tela de quem transmitia não está mais lá (fechou,
    // travou ou o PC desligou sem avisar). 4 seguidas (~6 s) = terminou; dá
    // tempo de a transmissão reiniciar sozinha se o helper tiver caído.
    if (!opened) s.unreachable = (s.unreachable || 0) + 1;
    const why = s.ended ? 'avisou que parou' : !stillLive && s.retries > 2 ? 'saiu da lista' : s.unreachable >= 4 ? 'não responde mais' : '';
    if (why) {
      window.tela.log(`${s.entry.name}: a transmissão terminou (${why})`);
      setTileStatus(s, 'A transmissão terminou.', true);
      s.video.srcObject = null;
      setTimeout(() => removeSession(s), 2500);
      return;
    }
    setTileStatus(s, s.connected ? 'Reconectando…' : 'Conectando…');
    setTimeout(() => connect(s, ipIndex + 1), 1500);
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

// Volume e mudo (lembrados entre aberturas). Só a sessão escolhida toca.
const vol = $('#volume');
function applyVolume() {
  const v = Number(localStorage.getItem('volume') ?? 100);
  const muted = localStorage.getItem('muted') === '1' || v === 0;
  vol.value = v;
  for (const s of sessions) {
    s.audio.volume = v / 100;
    s.audio.muted = muted || s.entry.id !== audioId || !!s.entry.isSelf;
  }
  $('#watch').classList.toggle('muted', muted);
}
vol.addEventListener('input', () => {
  localStorage.setItem('volume', vol.value);
  if (Number(vol.value) > 0) localStorage.setItem('muted', '0');
  applyVolume();
});
$('#btn-mute').addEventListener('click', () => {
  const muted = !$('#watch').classList.contains('muted');
  localStorage.setItem('muted', muted ? '1' : '0');
  if (!muted && Number(vol.value) === 0) localStorage.setItem('volume', '50');
  applyVolume();
});
applyVolume();

// Tela preta por muito tempo (comum em jogos em tela cheia exclusiva): mostra uma dica.
const probe = document.createElement('canvas');
probe.width = 32; probe.height = 18;
function checkBlack(s) {
  const v = s.video;
  if (v.readyState < 2 || !v.videoWidth) return;
  const ctx = probe.getContext('2d', { willReadFrequently: true });
  ctx.drawImage(v, 0, 0, 32, 18);
  const d = ctx.getImageData(0, 0, 32, 18).data;
  let sum = 0;
  for (let i = 0; i < d.length; i += 4) sum += d[i] + d[i + 1] + d[i + 2];
  const black = sum / (d.length / 4) / 3 < 4;
  s.blackChecks = black ? s.blackChecks + 1 : 0;
  if (s.blackChecks >= 3) {
    s.hint.textContent = `A tela está preta? Se ${s.entry.name} estiver num jogo, peça para colocar o jogo em "janela sem bordas".`;
    s.hint.hidden = false;
  } else if (!black) s.hint.hidden = true;
}

$('#btn-back').addEventListener('click', stopWatching);

// "Informações": FPS, resolução e ping de cada quadro (escondido por padrão).
let infoTimer = null;
let infoOpen = false;
$('#btn-info').addEventListener('click', () => {
  infoOpen = !infoOpen;
  for (const s of sessions) s.info.hidden = !infoOpen;
  $('#btn-info').classList.toggle('on', infoOpen);
  clearInterval(infoTimer);
  if (infoOpen) { updateInfo(); infoTimer = setInterval(updateInfo, 1000); }
});
async function updateInfo() {
  for (const s of sessions) {
    if (!s.pc) continue;
    let stats;
    try { stats = await s.pc.getStats(); } catch { continue; }
    let fps = null, width = null, height = null, rtt = null, pairId = null;
    stats.forEach((r) => {
      if (r.type === 'inbound-rtp' && r.kind === 'video') { fps = r.framesPerSecond; width = r.frameWidth; height = r.frameHeight; }
      if (r.type === 'transport' && r.selectedCandidatePairId) pairId = r.selectedCandidatePairId;
    });
    stats.forEach((r) => {
      if (r.type === 'candidate-pair' && (r.id === pairId || (!pairId && r.nominated)) && r.currentRoundTripTime != null) rtt = r.currentRoundTripTime;
    });
    s.info.querySelector('.i-fps').textContent = fps != null ? Math.round(fps) : '–';
    s.info.querySelector('.i-res').textContent = width ? `${width} × ${height}` : '–';
    s.info.querySelector('.i-ping').textContent = rtt != null ? `${Math.max(1, Math.round(rtt * 1000))} ms` : '–';
  }
}

// tela cheia: botão, duplo clique e tecla F; Esc sai
async function toggleFullscreen() {
  await window.tela.setFullscreen(!document.body.classList.contains('fullscreen'));
}
$('#btn-fullscreen').addEventListener('click', toggleFullscreen);
window.tela.onFullscreen((on) => document.body.classList.toggle('fullscreen', on));
document.addEventListener('keydown', (e) => {
  if (hkCapture) return; // gravando um atalho novo nas Configurações
  const typing = document.activeElement && ['INPUT', 'TEXTAREA'].includes(document.activeElement.tagName);
  if (e.key === 'Escape') {
    if (!$('#add-menu').hidden) $('#add-menu').hidden = true;
    else if (pointMode) setPointMode(false);
    else if (document.body.classList.contains('fullscreen')) window.tela.setFullscreen(false);
    else if (isWatching()) stopWatching();
    else $$('.modal-back').forEach((m) => { m.hidden = true; });
  }
  if (typing || !isWatching()) return;
  const hk = (state.config && state.config.hotkeys) || {};
  if (matchesAccel(e, hk.fullscreen)) { e.preventDefault(); toggleFullscreen(); }
  else if (matchesAccel(e, hk.mute)) { e.preventDefault(); $('#btn-mute').click(); }
});

// ---------- Janela flutuante ----------
// Uma janela nossa (sem moldura, sempre por cima; o main.js cuida dela). O
// vídeo "fonte" fica escondido na página e, ao abrir, muda para dentro dela.
// Trocar de transmissão só troca o que esse vídeo mostra: a janela continua.
// (Antes era o picture in picture do Chromium, que desenha um ícone torto num
// canto e não deixa redimensionar por ele.)
const pip = { video: el('video'), canvas: el('canvas'), stream: null, active: false, win: null, labelUntil: 0, labelTimer: null };
pip.video.className = 'pip-source';
pip.video.muted = true;
pip.video.playsInline = true;
pip.canvas.width = 640;
pip.canvas.height = 360;
document.body.append(pip.video);
pip.video.addEventListener('resize', () => {
  if (pip.active && pip.video.videoWidth && pip.video.videoHeight) window.tela.pipAspect(pip.video.videoWidth / pip.video.videoHeight);
});

function openPipWindow() {
  const w = window.open('about:blank', 'tela-pip');
  if (!w) throw new Error('a janela não abriu');
  const d = w.document;
  d.title = 'Tela';
  const css = d.createElement('link');
  css.rel = 'stylesheet';
  css.href = new URL('pip.css', location.href).href;
  d.head.append(css);
  const close = d.createElement('button');
  close.className = 'pip-close';
  close.title = 'Fechar (volta para a janela do Tela)';
  close.innerHTML = CLOSE;
  close.addEventListener('click', () => w.close());
  d.body.append(pip.video, close);
  pip.win = w;
  pip.active = true;
  setPointMode(false);
}

function closePip() {
  if (pip.win && !pip.win.closed) pip.win.close();
}

// Fechou (X, atalho ou parou de assistir): o vídeo volta para a página.
function pipClosed() {
  if (!pip.active) return;
  pip.active = false;
  pip.win = null;
  pip.video.srcObject = null;
  document.body.append(pip.video);
  // Ainda assistindo (fechou só a janela flutuante): volta para a tela grande,
  // mesmo que o Tela estivesse minimizado ou perto do relógio.
  if (isWatching()) window.tela.showWindow();
}
window.tela.onPipClosed(pipClosed);

// Quadro de aviso dentro da janela flutuante ("Assistindo: Beltrano").
function pipCard(text) {
  const g = pip.canvas.getContext('2d');
  g.fillStyle = '#0d0d12';
  g.fillRect(0, 0, 640, 360);
  g.fillStyle = '#ffffff';
  g.textAlign = 'center';
  g.textBaseline = 'middle';
  g.font = '600 34px "Segoe UI", sans-serif';
  g.fillText(text, 320, 180, 600);
  if (!pip.stream) pip.stream = pip.canvas.captureStream(10);
  if (pip.video.srcObject !== pip.stream) pip.video.srcObject = pip.stream;
}

function pipTarget() {
  return sessions.find((s) => s.entry.id === audioId) || sessions.find((s) => !s.entry.isSelf) || sessions[0] || null;
}

function syncPip() {
  if (!pip.active) return;
  const s = pipTarget();
  const stream = s && s.video.srcObject;
  if (Date.now() < pip.labelUntil) return; // mostrando o aviso de troca
  if (stream) {
    if (pip.video.srcObject !== stream) pip.video.srcObject = stream;
  } else {
    pipCard(s ? `Conectando a ${s.entry.isSelf ? 'você' : s.entry.name}…` : 'Ninguém ao vivo agora');
  }
  pip.video.play().catch(() => {});
}

function showPipLabel(text) {
  if (!pip.active) return;
  pip.labelUntil = Date.now() + 1200;
  pipCard(text);
  pip.video.play().catch(() => {});
  clearTimeout(pip.labelTimer);
  pip.labelTimer = setTimeout(() => { pip.labelUntil = 0; syncPip(); }, 1250);
}

function liveOthers() {
  return state.live.filter((a) => !a.self && !a.isSelf);
}

async function togglePip() {
  if (pip.active) {
    closePip();
    return;
  }
  if (!isWatching()) {
    const first = liveOthers()[0];
    if (!first) return;
    watch(first);
  }
  const s = pipTarget();
  // abre na hora (com um aviso) e troca para o vídeo assim que ele chegar
  if (s && s.video.srcObject) pip.video.srcObject = s.video.srcObject;
  else pipCard(s ? `Conectando a ${s.entry.name}…` : 'Ninguém ao vivo agora');
  try {
    openPipWindow();
    await pip.video.play().catch(() => {});
    if (pip.video.videoWidth) window.tela.pipAspect(pip.video.videoWidth / pip.video.videoHeight);
    syncPip();
  } catch (err) {
    window.tela.log('janela flutuante não abriu: ' + err.message);
  }
}
$('#btn-pip').addEventListener('click', togglePip);

// Próxima/anterior: troca de quem você está assistindo, sem sair do jogo.
function switchStream(dir) {
  const list = liveOthers();
  if (!list.length) { showPipLabel('Ninguém ao vivo agora'); return; }
  const cur = pipTarget();
  const idx = cur ? list.findIndex((a) => a.id === cur.entry.id) : -1;
  const next = list[idx < 0 ? (dir > 0 ? 0 : list.length - 1) : (idx + dir + list.length) % list.length];
  if (cur && next.id === cur.entry.id) { showPipLabel(`Assistindo: ${next.name}`); return; }
  const already = sessions.find((s) => s.entry.id === next.id);
  if (already) {
    audioId = next.id;
    layout();
    applyVolume();
  } else if (!isWatching()) {
    watch(next);
  } else {
    addSession(next);
    audioId = next.id;
    if (cur && !cur.entry.isSelf) removeSession(cur); // troca: sai o anterior, entra o novo
    layout();
    applyVolume();
  }
  showPipLabel(`Assistindo: ${next.name}`);
}

// Chamado pelo processo principal quando um atalho global é apertado.
window.__telaHotkey = async (action) => {
  if (action === 'pip') return togglePip();
  if (action === 'pipMute') {
    if (!isWatching()) return;
    $('#btn-mute').click();
    showPipLabel($('#watch').classList.contains('muted') ? 'Som desligado' : 'Som ligado');
    return;
  }
  if (action === 'next' || action === 'prev') {
    switchStream(action === 'next' ? 1 : -1);
    // com o Tela fora de foco (jogando), abre a janela flutuante sozinho
    if (!pip.active && !document.hasFocus()) await togglePip();
  }
};

// ---------- Atalhos: formato, comparação e gravação ----------
const KEY_NAMES = {
  ArrowRight: 'Right', ArrowLeft: 'Left', ArrowUp: 'Up', ArrowDown: 'Down', Space: 'Space', Enter: 'Enter',
  Home: 'Home', End: 'End', PageUp: 'PageUp', PageDown: 'PageDown', Insert: 'Insert', Backquote: '`',
  Minus: '-', Equal: '=', BracketLeft: '[', BracketRight: ']', Backslash: '\\', Semicolon: ';', Quote: "'",
  Comma: ',', Period: '.', Slash: '/', NumpadAdd: 'numadd', NumpadSubtract: 'numsub', NumpadMultiply: 'nummult',
  NumpadDivide: 'numdiv', NumpadDecimal: 'numdec',
};
function keyName(code) {
  if (/^Key[A-Z]$/.test(code)) return code.slice(3);
  if (/^Digit\d$/.test(code)) return code.slice(5);
  if (/^F([1-9]|1\d|2[0-4])$/.test(code)) return code;
  if (/^Numpad\d$/.test(code)) return 'num' + code.slice(6);
  return KEY_NAMES[code] || null;
}
function eventToAccel(e) {
  const key = keyName(e.code);
  if (!key) return null; // só modificadores, ou tecla não suportada
  const mods = [];
  if (e.ctrlKey) mods.push('Ctrl');
  if (e.altKey) mods.push('Alt');
  if (e.shiftKey) mods.push('Shift');
  if (e.metaKey) mods.push('Super');
  return [...mods, key].join('+');
}
function matchesAccel(e, acc) {
  if (!acc) return false;
  const got = eventToAccel(e);
  return !!got && got.toLowerCase() === acc.toLowerCase();
}
const PRETTY = { Right: '→', Left: '←', Up: '↑', Down: '↓', Space: 'Espaço' };
function prettyAccel(acc) {
  if (!acc) return 'Desligado';
  return acc.split('+').map((p) => PRETTY[p] || p).join(' + ');
}
const HK_LABELS = { fullscreen: 'Tela cheia', mute: 'Silenciar', pip: 'Janela flutuante', pipMute: 'Silenciar dentro do jogo', next: 'Próxima transmissão', prev: 'Transmissão anterior' };
const HK_GLOBAL = ['pip', 'pipMute', 'next', 'prev'];
const HK_DEFAULT = { fullscreen: 'F', mute: 'M', pip: 'Ctrl+Alt+P', pipMute: 'Ctrl+Alt+M', next: 'Ctrl+Alt+Right', prev: 'Ctrl+Alt+Left' };
let hkCapture = null; // ação sendo gravada
let hkStatus = {};

function hkMessage(text) {
  $('#hk-msg').hidden = !text;
  $('#hk-msg').textContent = text || '';
}
function renderHotkeys() {
  const hk = state.config.hotkeys || HK_DEFAULT;
  $$('.hk').forEach((b) => {
    const a = b.dataset.hk;
    b.classList.toggle('capturing', hkCapture === a);
    b.classList.toggle('off', !hk[a] && hkCapture !== a);
    b.classList.toggle('busy', hkStatus[a] === 'busy' && hkCapture !== a);
    b.textContent = hkCapture === a ? 'Aperte as teclas…' : prettyAccel(hk[a]);
    b.title = hkStatus[a] === 'busy' ? 'Outro programa já usa esse atalho: escolha outro' : '';
  });
  $('#btn-fullscreen').title = `Tela cheia${hk.fullscreen ? ` (${prettyAccel(hk.fullscreen)})` : ''}`;
  $('#btn-mute').title = `Silenciar${hk.mute ? ` (${prettyAccel(hk.mute)})` : ''}`;
  $('#btn-pip').title = `Janela flutuante${hk.pip ? ` (${prettyAccel(hk.pip)})` : ''}`;
  const busy = Object.keys(hkStatus).filter((a) => hkStatus[a] === 'busy');
  if (!hkCapture && busy.length) hkMessage(`Outro programa já usa o atalho de "${HK_LABELS[busy[0]]}". Escolha outro.`);
}
async function stopCapture() {
  hkCapture = null;
  await window.tela.pauseHotkeys(false);
  renderHotkeys();
}
async function saveHotkey(action, acc) {
  const hk = { ...(state.config.hotkeys || HK_DEFAULT), [action]: acc };
  state.config = await window.tela.setConfig({ hotkeys: hk });
  await stopCapture();
  hkStatus = await window.tela.hotkeyStatus();
  renderHotkeys();
}
$$('.hk').forEach((b) => b.addEventListener('click', async () => {
  hkMessage('');
  hkCapture = b.dataset.hk;
  await window.tela.pauseHotkeys(true);
  renderHotkeys();
}));
document.addEventListener('keydown', async (e) => {
  if (!hkCapture) return;
  e.preventDefault();
  e.stopPropagation();
  const action = hkCapture;
  if (e.key === 'Escape') { await stopCapture(); return; }
  if (e.key === 'Delete' || e.key === 'Backspace') { await saveHotkey(action, ''); return; }
  const acc = eventToAccel(e);
  if (!acc) return; // ainda só apertou Ctrl/Alt/Shift: espera a tecla
  const global = HK_GLOBAL.includes(action);
  if (global && !/(^|\+)(Ctrl|Alt|Super)\+/.test(acc) && !/^F\d+$/.test(acc)) {
    hkMessage('Esse atalho funciona dentro do jogo, então precisa de Ctrl ou Alt junto (ex.: Ctrl + Alt + P) ou de uma tecla F.');
    return;
  }
  const hk = state.config.hotkeys || HK_DEFAULT;
  const clash = Object.keys(hk).find((a) => a !== action && hk[a] && hk[a].toLowerCase() === acc.toLowerCase());
  if (clash) { hkMessage(`Esse atalho já está em "${HK_LABELS[clash]}".`); return; }
  await saveHotkey(action, acc);
}, true);
$('#hk-reset').addEventListener('click', async () => {
  state.config = await window.tela.setConfig({ hotkeys: { ...HK_DEFAULT } });
  hkStatus = await window.tela.hotkeyStatus();
  hkMessage('');
  renderHotkeys();
});
window.tela.onHotkeys((st) => { hkStatus = st || {}; if (state.config) renderHotkeys(); });

// ---------- Diagnóstico ----------
// O que mais está acontecendo neste PC enquanto você assiste (vai em cada linha).
function diagContext() {
  const b = state.broadcast;
  const live = !!(b && !b.ended && (b.live || b.starting));
  const parts = [];
  if (live) parts.push(`você transmitindo ${b.res ? b.res + 'p' : 'fonte'} ${b.fps || '?'} fps${b.reduced ? ' (reduzida: ' + (b.reason || '?') + ')' : ''}, ${b.viewers || 0} assistindo`);
  else parts.push('você não está transmitindo');
  parts.push(pip.active ? 'janela flutuante' : document.body.classList.contains('fullscreen') ? 'tela cheia' : 'na janela');
  parts.push(document.hasFocus() ? 'Tela em foco' : 'Tela fora de foco');
  if (sessions.length > 1) parts.push(`assistindo ${sessions.length} ao mesmo tempo`);
  return { live, text: parts.join(', ') };
}
function newSummaryPart() { return { secs: 0, freezes: 0, freezeSecs: 0, lost: 0, dropped: 0 }; }
function logSummary(s) {
  if (!s.summary) return;
  const fmt = (p) => `${(p.secs / 60).toFixed(1)} min, ${p.freezes} travadas (${p.freezeSecs.toFixed(1)} s)`
    + `${p.secs ? `, ${(p.freezes / (p.secs / 60)).toFixed(1)} por minuto` : ''}, ${p.lost} pacotes perdidos, ${p.dropped} quadros descartados`;
  window.tela.log(`RESUMO ${s.entry.name}: assistiu ${((Date.now() - s.started) / 60000).toFixed(1)} min`
    + ` | enquanto você transmitia: ${fmt(s.summary.live)} | sem transmitir: ${fmt(s.summary.idle)}`);
}
window.addEventListener('beforeunload', () => sessions.forEach(logSummary));
// Avisa o processo principal se está assistindo (ele registra a carga do PC).
setInterval(() => window.tela.diagState({ watching: sessions.length, pip: pip.active }), 5000);

// Ping alto: quando o ZeroTier deixa de ligar os dois PCs direto e passa pelo
// servidor dele, o ping pula de poucos ms para ~120 ou ~240 ms. Um pacote que
// precisa ser reenviado leva um ping inteiro para chegar; com o buffer mínimo o
// quadro já foi descartado, a imagem trava e pede imagem nova. Enquanto o ping
// estiver alto, o vídeo (e o som, para não perder a sincronia) espera um pouco
// mais — troca travadas por um atraso pequeno. Volta ao mínimo quando o ping cai.
const HIGH_RTT = 0.15, LOW_RTT = 0.08;
setInterval(async () => {
  for (const s of sessions) {
    if (!s.pc || s.pc.connectionState !== 'connected') continue;
    let st;
    try { st = await s.pc.getStats(); } catch { continue; }
    let rtt = null, pairId = null;
    st.forEach((r) => { if (r.type === 'transport' && r.selectedCandidatePairId) pairId = r.selectedCandidatePairId; });
    st.forEach((r) => { if (r.type === 'candidate-pair' && r.id === pairId) rtt = r.currentRoundTripTime; });
    if (rtt == null) continue;
    let target = s.jbTarget || 0;
    if (rtt >= HIGH_RTT) target = Math.min(500, Math.round(rtt * 1000 + 60));
    else if (rtt < LOW_RTT) target = 0;
    // Só mexe se mudou bastante (o ping oscila alguns ms o tempo todo).
    if (Math.abs(target - (s.jbTarget || 0)) < 40) continue;
    const before = s.jbTarget || 0;
    s.jbTarget = target;
    for (const r of s.pc.getReceivers()) { try { r.jitterBufferTarget = target; } catch {} }
    window.tela.log(target
      ? `${s.entry.name}: ping ${Math.round(rtt * 1000)} ms (o ZeroTier deve estar passando pelo servidor dele, não direto): segurando o vídeo ${target} ms para não travar`
      : `${s.entry.name}: ping voltou a ${Math.round(rtt * 1000)} ms: buffer de volta ao mínimo (era ${before} ms)`);
  }
}, 3000);

// A cada 10 s, registra no log como cada transmissão está chegando
// (para diagnosticar problemas de rede com amigos).
setInterval(async () => {
  for (const s of sessions) {
    if (!s.pc || s.pc.connectionState !== 'connected') continue;
    let st;
    try { st = await s.pc.getStats(); } catch { continue; }
    let v = null, rtt = null, pairId = null;
    st.forEach((r) => {
      if (r.type === 'inbound-rtp' && r.kind === 'video') v = r;
      if (r.type === 'transport' && r.selectedCandidatePairId) pairId = r.selectedCandidatePairId;
    });
    st.forEach((r) => { if (r.type === 'candidate-pair' && r.id === pairId) rtt = r.currentRoundTripTime; });
    if (!v) continue;
    // Reconectou: os contadores recomeçam do zero (senão saem números negativos).
    const prev = s.diag && s.diag.pc === s.pc ? s.diag : {};
    const secs = prev.t ? (v.timestamp - prev.t) / 1000 : null;
    const d = (k) => (v[k] ?? 0) - (prev[k] ?? 0);
    if (secs) {
      const frames = d('framesDecoded');
      const jb = d('jitterBufferEmittedCount') ? Math.round(1000 * d('jitterBufferDelay') / d('jitterBufferEmittedCount')) : '?';
      const dec = frames ? (1000 * d('totalDecodeTime') / frames).toFixed(1) : '?';
      // Variação do intervalo entre quadros mostrados: alta = imagem "engasgando".
      let ifd = '?';
      if (frames > 1) {
        const mean = d('totalInterFrameDelay') / frames;
        ifd = `${Math.round(mean * 1000)} ± ${Math.round(Math.sqrt(Math.max(0, d('totalSquaredInterFrameDelay') / frames - mean * mean)) * 1000)} ms`;
      }
      const ctx = diagContext();
      // Muitos pedidos de keyframe sem perda de pacotes = o decoder deste PC
      // não está conseguindo (não é a internet).
      if (d('pliCount') >= 10 && d('packetsLost') === 0) ctx.text += ', ATENÇÃO: decoder deste PC pedindo keyframe sem perder pacotes';
      window.tela.log(`${s.entry.name} (${s.ws && s.ws.url}): ${(frames / secs).toFixed(1)} quadros/s,`
        + ` ${v.frameWidth}x${v.frameHeight}, ${(d('bytesReceived') * 8 / secs / 1000).toFixed(0)} kbps,`
        + ` pacotes perdidos ${d('packetsLost')}, pedidos de reenvio ${d('nackCount')}, pedidos de keyframe ${d('pliCount')},`
        + ` quadros descartados ${d('framesDropped')}, travadas ${d('freezeCount')} (${d('totalFreezesDuration').toFixed(2)} s),`
        + ` intervalo entre quadros ${ifd}, decodificar ${dec} ms/quadro,`
        + ` ping ${rtt != null ? Math.round(rtt * 1000) : '?'} ms, buffer ${jb} ms${v.decoderImplementation ? ', decoder ' + v.decoderImplementation : ''}`
        + ` [${ctx.text}]`);
      // Resumo por sessão, separado entre "você transmitindo" e "não": responde
      // na hora se a imagem só trava quando você também está ao vivo.
      const part = s.summary[ctx.live ? 'live' : 'idle'];
      part.secs += secs;
      part.freezes += d('freezeCount');
      part.freezeSecs += d('totalFreezesDuration');
      part.lost += d('packetsLost');
      part.dropped += d('framesDropped');
    }
    s.diag = { pc: s.pc, t: v.timestamp, framesDecoded: v.framesDecoded, bytesReceived: v.bytesReceived, packetsLost: v.packetsLost,
      nackCount: v.nackCount, pliCount: v.pliCount, framesDropped: v.framesDropped, freezeCount: v.freezeCount,
      totalFreezesDuration: v.totalFreezesDuration, jitterBufferDelay: v.jitterBufferDelay,
      jitterBufferEmittedCount: v.jitterBufferEmittedCount, totalDecodeTime: v.totalDecodeTime,
      totalInterFrameDelay: v.totalInterFrameDelay, totalSquaredInterFrameDelay: v.totalSquaredInterFrameDelay };
  }
}, 10000);

// esconde os controles quando o mouse fica parado
let idleTimer = null;
function showBars() {
  $('#watch').classList.remove('idle');
  clearTimeout(idleTimer);
  idleTimer = setTimeout(() => { if ($('#add-menu').hidden) $('#watch').classList.add('idle'); }, 2500);
}
$('#watch').addEventListener('mousemove', showBars);

// ---------- Tema ----------
// Todos menos "classic" usam o theme.css; "classic" desliga o theme.css e fica
// só o estilo base. Neon é uma variação do Pôr do sol (mesmo cenário).
// Os outros ganham "theme-var" + "theme-<nome>": cenário próprio (sem sol e
// palmeiras), letras e botões mais limpos. O "custom" (Personalizado) põe as
// cores escolhidas direto no <body> e liga o fundo animado com "ct-<cena>".
const THEMES = ['sunset', 'neon', 'classic', 'aurora', 'oceano', 'sakura', 'grafite', 'floresta', 'vulcao', 'galaxia', 'chuva', 'pixel', 'custom'];
const VAR_THEMES = ['aurora', 'oceano', 'sakura', 'grafite', 'floresta', 'vulcao', 'galaxia', 'chuva', 'pixel', 'custom'];
const CT = window.TelaCustomTheme;
let customVarNames = [];
function applyTheme(name, custom = state.config && state.config.customTheme) {
  if (!THEMES.includes(name)) name = 'sunset';
  $('#theme-css').disabled = name === 'classic';
  for (const t of THEMES) document.body.classList.toggle(`theme-${t}`, t === name && t !== 'sunset' && t !== 'classic');
  document.body.classList.toggle('theme-var', VAR_THEMES.includes(name));
  $$('.theme-opt').forEach((b) => b.classList.toggle('on', b.dataset.theme === name));

  // tema Personalizado: tira as cores da vez anterior e põe as novas
  for (const v of customVarNames) document.body.style.removeProperty(v);
  customVarNames = [];
  for (const sc of CT.SCENES) document.body.classList.remove(`ct-${sc}`);
  const d = CT.derive(custom);
  $('#sw-custom').style.background = d.swatch;
  if (name === 'custom') {
    for (const [k, v] of Object.entries(d.vars)) document.body.style.setProperty(k, v);
    customVarNames = Object.keys(d.vars);
    document.body.classList.add(`ct-${d.scene}`);
  }
  $('#custom-theme').hidden = name !== 'custom';
}
$$('.theme-opt').forEach((b) => b.addEventListener('click', async () => {
  applyTheme(b.dataset.theme);
  if (b.dataset.theme === 'custom') fillCustomInputs();
  state.config = await window.tela.setConfig({ theme: b.dataset.theme });
}));

// Personalizado: muda na hora enquanto você mexe e salva logo depois que para.
function currentCustom() { return CT.normalize(state.config.customTheme); }
function fillCustomInputs(ct = currentCustom()) {
  $('#ct-bg').value = ct.bg;
  $('#ct-accent').value = ct.accent;
  $('#ct-accent2').value = ct.accent2;
  $('#ct-scene').value = ct.scene;
}
let customSaveTimer = null;
function customChanged(patch) {
  const ct = CT.normalize({ ...currentCustom(), ...patch });
  state.config = { ...state.config, theme: 'custom', customTheme: ct };
  fillCustomInputs(ct);
  applyTheme('custom', ct);
  clearTimeout(customSaveTimer);
  customSaveTimer = setTimeout(async () => {
    state.config = await window.tela.setConfig({ theme: 'custom', customTheme: state.config.customTheme });
  }, 300);
}
for (const [id, key] of [['#ct-bg', 'bg'], ['#ct-accent', 'accent'], ['#ct-accent2', 'accent2']]) {
  $(id).addEventListener('input', () => customChanged({ [key]: $(id).value }));
}
$('#ct-scene').addEventListener('change', () => customChanged({ scene: $('#ct-scene').value }));
$('#ct-random').addEventListener('click', () => customChanged(CT.random()));
$('#ct-reset').addEventListener('click', () => customChanged({ ...CT.DEFAULT, scene: currentCustom().scene }));

// Cenários animados só se mexem quando você está olhando o Tela: pausam com a
// janela fora de foco (jogando, no Discord...) ou enquanto você transmite.
function updateSceneAnimation() {
  const live = state.broadcast && !state.broadcast.ended;
  const paused = !document.hasFocus() || document.visibilityState !== 'visible' || !!live;
  document.body.classList.toggle('anim-paused', paused);
}
window.addEventListener('focus', updateSceneAnimation);
window.addEventListener('blur', updateSceneAnimation);
document.addEventListener('visibilitychange', updateSceneAnimation);
window.tela.onBroadcast(() => setTimeout(updateSceneAnimation, 0));
// ---------- Configurações ----------
function openSettings() {
  hkMessage('');
  renderHotkeys();
  $('#set-name').value = state.config.name;
  $('#set-tray').checked = state.config.closeToTray !== false;
  $('#set-notify-live').checked = state.config.notifyLive !== false;
  applyTheme(state.config.theme);
  fillCustomInputs();
  $('#set-peers').value = (state.config.peers || []).join('\n');
  if (swDecodeAtStart === null) swDecodeAtStart = state.config.softwareDecode === true;
  $('#set-swdecode').checked = state.config.softwareDecode === true;
  $('#swdecode-msg').hidden = $('#set-swdecode').checked === swDecodeAtStart;
  const uh = [-1, 0, 1, 3, 6, 12, 24].includes(state.config.updateHours) ? state.config.updateHours : 6;
  $('#set-update-hours').value = String(uh);
  $('#check-update-msg').hidden = true;
  window.tela.getPhone().then(renderPhone);
  show('settings');
  $('#set-name').focus();
}
$('#btn-settings').addEventListener('click', openSettings);

// Clicar no seu nome (canto de cima) muda o nome ali mesmo; a engrenagem
// continua abrindo as Configurações.
$('#me').addEventListener('click', () => {
  const input = $('#me-edit');
  input.value = state.config.name;
  $('#me').hidden = true;
  input.hidden = false;
  input.focus();
  input.select();
});
async function finishMeEdit(save) {
  const input = $('#me-edit');
  if (input.hidden) return;
  input.hidden = true;
  $('#me').hidden = false;
  const name = input.value.trim();
  if (save && name && name !== state.config.name) {
    state.config = await window.tela.setConfig({ name });
    renderMe();
  }
}
$('#me-edit').addEventListener('keydown', (e) => {
  e.stopPropagation(); // Esc aqui só cancela o nome
  if (e.key === 'Enter') finishMeEdit(true);
  else if (e.key === 'Escape') finishMeEdit(false);
});
$('#me-edit').addEventListener('blur', () => finishMeEdit(true));
$('#btn-logs').addEventListener('click', () => window.tela.openLogs());
$$('.btn-report').forEach((b) => {
  const label = b.textContent;
  b.addEventListener('click', async () => {
    const r = await window.tela.copyReport();
    b.textContent = r === 'saved' ? 'Salvo na Área de Trabalho: arraste "Relatório do Tela" para a conversa'
      : 'Copiado! Cole na conversa com quem vai te ajudar';
    setTimeout(() => { b.textContent = label; }, 5000);
  });
});
$('#set-tray').addEventListener('change', async () => {
  state.config = await window.tela.setConfig({ closeToTray: $('#set-tray').checked });
});
$('#set-notify-live').addEventListener('change', async () => {
  state.config = await window.tela.setConfig({ notifyLive: $('#set-notify-live').checked });
});

// Ver no celular: liga na hora (sem esperar o Salvar), como as opções acima.
const PHONE_ERRORS = {
  no_lan: 'Este PC está sem rede de casa (cabo ou Wi-Fi). Tentando de novo…',
  no_zerotier: 'O ZeroTier está desligado. Tentando de novo…',
};
function renderPhone(p) {
  $('#set-phone').checked = !!p.on;
  $('#phone-panel').hidden = !(p.on && p.ok);
  $('#phone-msg').hidden = !p.on || p.ok;
  $('#phone-msg').textContent = p.error ? PHONE_ERRORS[p.error] || 'Não deu para ligar agora. Tentando de novo…' : 'Ligando…';
  if (!p.ok) return;
  $('#phone-code').textContent = `${p.code.slice(0, 3)} ${p.code.slice(3)}`;
  $('#phone-ip').textContent = (p.ips || []).join(' ou ');
  $('#phone-count').textContent = p.phones ? `${p.phones} celular${p.phones > 1 ? 'es' : ''} com o Tela aberto agora.` : '';
}
window.tela.onPhone(renderPhone);
$('#set-phone').addEventListener('change', async () => {
  const on = $('#set-phone').checked;
  // O celular se conecta a este PC: precisa da mesma regra do firewall de quem transmite.
  if (on && !(await window.tela.firewallCheck())) {
    $('#phone-msg').hidden = false;
    $('#phone-msg').textContent = 'O Windows vai pedir permissão: clique em Sim.';
    if (!(await window.tela.firewallSetup())) {
      $('#set-phone').checked = false;
      $('#phone-msg').textContent = 'Sem a permissão do Windows, o celular não consegue se conectar a este PC.';
      return;
    }
  }
  renderPhone(await window.tela.setPhone(on));
});
$('#btn-phone-forget').addEventListener('click', async (e) => {
  const b = e.currentTarget;
  const label = 'Desconectar todos os celulares';
  await window.tela.forgetPhones();
  b.textContent = 'Pronto: cada celular vai precisar do código de novo';
  setTimeout(() => { b.textContent = label; }, 5000);
});

// Clicou no aviso "Fulano está ao vivo" (perto do relógio): abre assistindo.
window.tela.onWatchRequest((id) => {
  const a = (state.discovered || []).find((x) => x.id === id);
  if (!a) { window.tela.log('aviso clicado, mas a transmissão já terminou'); return; }
  if (sessions.some((s) => s.entry.id === id)) return; // já está assistindo
  window.tela.log(`aviso clicado: assistindo ${a.name}`);
  watch(a);
});
// Decodificar pelo processador: o Chromium só lê isso ao abrir.
let swDecodeAtStart = null;
$('#set-swdecode').addEventListener('change', async () => {
  const on = $('#set-swdecode').checked;
  state.config = await window.tela.setConfig({ softwareDecode: on });
  window.tela.log(`configuração: decodificar pelo processador ${on ? 'ligado' : 'desligado'} (vale ao reabrir)`);
  $('#swdecode-msg').hidden = on === swDecodeAtStart;
});
$('#btn-relaunch').addEventListener('click', () => window.tela.relaunch());

// Configurações > Atualizações: de quanto em quanto tempo procurar (vale na hora).
$('#set-update-hours').addEventListener('change', async () => {
  state.config = await window.tela.setConfig({ updateHours: Number($('#set-update-hours').value) });
});
$('#btn-check-update').addEventListener('click', async () => {
  const msg = $('#check-update-msg');
  const btn = $('#btn-check-update');
  btn.disabled = true;
  msg.hidden = false;
  msg.textContent = 'Procurando…';
  const r = await window.tela.checkUpdate();
  btn.disabled = false;
  msg.textContent = r.status === 'new' ? `Saiu a versão ${r.version}! Use o botão Atualizar lá em cima.`
    : r.status === 'current' ? `Você já está na versão mais nova (${r.version}).`
    : r.status === 'off' ? 'Em modo de desenvolvimento o Tela não procura atualização.'
    : `Não deu para procurar agora: ${r.error || 'sem resposta'}.`;
});

// Créditos: a largura de cada barra (style="" no HTML é bloqueado pela CSP).
$$('.credit-bar i').forEach((i) => { i.style.width = `${i.dataset.pct}%`; });
window.tela.getVersion().then((v) => { $('#app-version').textContent = `Tela ${v}`; });

// Atualização automática: o main avisa quando sai versão nova no GitHub.
function showUpdate(u) {
  if (!u) return;
  $('#update-bar').hidden = false;
  $('#update-bar').classList.remove('error');
  $('#update-text').textContent = `Nova versão ${u.version} disponível`;
  $('#btn-update').disabled = false;
  $('#btn-update').textContent = 'Atualizar';
}
window.tela.getUpdate().then(showUpdate);
window.tela.onUpdate(showUpdate);
window.tela.onUpdateProgress((p) => {
  const btn = $('#btn-update');
  if (p.error) {
    $('#update-bar').classList.add('error');
    $('#update-text').textContent = `Não deu para atualizar: ${p.error}`;
    btn.disabled = false;
    btn.textContent = 'Tentar de novo';
  } else if (p.done) {
    btn.textContent = 'Reabrindo…';
  } else {
    btn.textContent = p.total ? `Baixando… ${Math.floor((p.got / p.total) * 100)}%` : 'Baixando…';
  }
});
$('#btn-update').addEventListener('click', () => {
  $('#update-bar').classList.remove('error');
  $('#update-text').textContent = 'Atualizando o Tela';
  $('#btn-update').disabled = true;
  $('#btn-update').textContent = 'Baixando…';
  window.tela.installUpdate();
});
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
  applyTheme(state.config.theme);
  updateSceneAnimation();
  hkStatus = await window.tela.hotkeyStatus();
  renderHotkeys();
  renderMe();
  renderLive();
  state.broadcast = await window.tela.getBroadcast();
  renderBroadcast();
  $('#boot').classList.add('gone');
  setTimeout(() => $('#boot').remove(), 300);
})();
