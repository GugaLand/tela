'use strict';
// Página do app. Fala com o Tela do PC (helper/phone.go) por WebSocket e recebe
// o vídeo por WebRTC, tudo dentro da rede de casa. "Android" são as funções do
// MainActivity.java; sem ele (teste no navegador), elas viram nada.
const $ = (s) => document.querySelector(s);
const native = window.Android || { find() { setTimeout(() => fromApp('find-end', {}), 500); }, setFullscreen() {}, keepAwake() {}, version: () => 'teste', device: () => 'Navegador', checkUpdate() {}, installUpdate() {}, log: console.log,
  hasPip: () => true, pip() {}, pipReady() {}, setColors() {}, report() {} };
const log = (m) => native.log(m);
const load = (k, d) => { try { return JSON.parse(localStorage.getItem(k)) ?? d; } catch { return d; } };
const save = (k, v) => localStorage.setItem(k, JSON.stringify(v));
const PORT = 47810;

let keys = load('keys', {}); // id do PC -> chave recebida ao digitar o código
let pc = load('pc', null); // último PC: { id, ip, port, name }
let ctl = null; // conexão da lista
let live = [];
let found = [];
let paused = false;
let screen = 'find';

function show(s) {
  screen = s;
  for (const x of ['find', 'code', 'live', 'set']) $(`#s-${x}`).hidden = x !== s;
  $('#btn-pc').hidden = s !== 'live';
  $('#btn-set').hidden = s === 'set';
}

// ---------- achar o PC ----------
function find() {
  found = [];
  $('#pcs').replaceChildren();
  $('#find-help').hidden = true;
  $('#find-spin').hidden = false;
  $('#find-title').textContent = 'Procurando seu PC…';
  show('find');
  native.find();
}
function onFound(p) {
  const e = { id: p.id, ip: p.ip, port: p.port || PORT, name: p.pc || 'PC' };
  if (found.some((f) => f.id === e.id)) return;
  found.push(e);
  log(`PC encontrado: ${e.name} (${e.ip})`);
  // O PC de sempre: entra direto, mesmo que o roteador tenha mudado o endereço.
  if (screen === 'find' && keys[e.id] && (!pc || pc.id === e.id)) { open(e); return; }
  if (screen !== 'find') return;
  $('#find-help').hidden = true;
  const b = document.createElement('button');
  b.className = 'card';
  b.innerHTML = '<div class="av"></div><div class="t"><b></b><span></span></div>';
  b.querySelector('.av').textContent = [...e.name][0].toUpperCase();
  b.querySelector('b').textContent = `Tela de ${e.name}`;
  b.querySelector('span').textContent = e.ip;
  b.onclick = () => open(e);
  $('#pcs').append(b);
  $('#find-title').textContent = 'Escolha o PC';
  $('#find-spin').hidden = true;
}
function onFindEnd() {
  if (screen !== 'find' || found.length) return;
  log('nenhum PC respondeu à busca');
  $('#find-spin').hidden = true;
  $('#find-title').textContent = 'Não achei o Tela no seu Wi-Fi';
  $('#find-help').hidden = false;
}

// ---------- conexão com o PC ----------
// Abre um WebSocket já identificado. Resolve com { ws, ok } ou { denied } ou { error }.
function dial(p, first) {
  return new Promise((resolve) => {
    let ws;
    try { ws = new WebSocket(`ws://${p.ip}:${p.port}/cel`); } catch { resolve({ error: true }); return; }
    const t = setTimeout(() => { ws.onclose = null; ws.close(); resolve({ error: true }); }, 5000);
    ws.onopen = () => ws.send(JSON.stringify(first));
    ws.onmessage = (ev) => {
      const m = JSON.parse(ev.data);
      clearTimeout(t);
      ws.onmessage = null;
      if (m.type === 'ok') resolve({ ws, ok: m });
      else { ws.onclose = null; ws.close(); resolve({ denied: m.reason }); }
    };
    ws.onclose = () => { clearTimeout(t); resolve({ error: true }); };
  });
}

let opening = 0;
async function open(p) {
  const turn = ++opening;
  if (p.id && !keys[p.id]) { askCode(p); return; }
  const r = await dial(p, { type: 'hello', key: keys[p.id] || '' });
  if (turn !== opening || paused) { if (r.ws) r.ws.close(); return; }
  if (r.ok) return attach(p, r);
  log(r.denied ? `o PC ${p.ip} pediu o código de novo` : `o PC ${p.ip} não respondeu`);
  if (r.denied) { delete keys[p.id]; save('keys', keys); askCode(p); return; }
  if (screen === 'set') { back = 'find'; setTimeout(() => { if (turn === opening && !paused) open(p); }, 3000); return; }
  if (screen === 'live') setTimeout(() => { if (turn === opening && !paused) find(); }, 1500);
  else find();
}
function attach(p, r) {
  pc = { id: r.ok.id, ip: p.ip, port: p.port, name: r.ok.pc || p.name || 'PC' };
  keys[pc.id] = r.ok.key;
  save('keys', keys); save('pc', pc);
  log(`ligado ao PC de ${pc.name} (${pc.ip})`);
  if (ctl) { ctl.onclose = null; ctl.close(); }
  ctl = r.ws;
  $('#btn-pc').textContent = `PC de ${pc.name}`;
  ctl.onmessage = (ev) => { const m = JSON.parse(ev.data); if (m.type === 'live') { live = m.list || []; renderLive(); } };
  ctl.onclose = () => { log('conexão com o PC caiu'); ctl = null; if (!paused) open(pc); };
  ctl.send(JSON.stringify({ type: 'list' }));
  if (screen === 'set') back = 'live'; else show('live');
}

// ---------- código ----------
let codePc = null;
function askCode(p) {
  codePc = p;
  $('#code-pc').textContent = p.name ? ` de ${p.name}` : '';
  $('#in-code').value = '';
  $('#code-err').textContent = '';
  show('code');
  $('#in-code').focus();
}
$('#f-code').addEventListener('submit', async (e) => {
  e.preventDefault();
  const code = $('#in-code').value.replace(/\D/g, '');
  if (code.length !== 6) { $('#code-err').textContent = 'O código tem 6 números.'; return; }
  $('#code-err').textContent = '';
  const btn = e.target.querySelector('button');
  btn.disabled = true;
  const r = await dial(codePc, { type: 'pair', code, device: native.device() });
  btn.disabled = false;
  if (r.ok) { opening++; attach(codePc, r); $('#in-code').blur(); }
  else $('#code-err').textContent = r.denied ? 'Código errado. Confira no Tela do PC: ele pode ter mudado.' : 'O PC não respondeu. Ele está com o Tela aberto?';
});
$('#btn-code-back').onclick = () => { opening++; pc = null; save('pc', null); find(); };
$('#btn-pc').onclick = () => { opening++; if (ctl) { ctl.onclose = null; ctl.close(); ctl = null; } pc = null; save('pc', null); find(); };
$('#btn-find').onclick = find;
$('#f-ip').addEventListener('submit', (e) => {
  e.preventDefault();
  const ip = $('#in-ip').value.trim();
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(ip)) askCode({ ip, port: PORT, name: '' });
});

// ---------- lista ----------
function renderLive() {
  $('#empty').hidden = live.length > 0;
  $('#cards').replaceChildren(...live.map((a) => {
    const b = document.createElement('button');
    b.className = 'card';
    b.innerHTML = '<div class="av"></div><div class="t"><b></b><span></span></div><i>AO VIVO</i>';
    b.querySelector('.av').textContent = [...(a.name || '?')][0].toUpperCase();
    b.querySelector('b').textContent = a.name + (a.self ? ' (você)' : '');
    b.querySelector('span').textContent = a.title || '';
    b.onclick = () => watch(a);
    return b;
  }));
}

// ---------- assistir ----------
let s = null; // sessão: { entry, ws, rtc, tries, jb, closed }
const video = $('#video'), audio = $('#audio');
function setStatus(t, spin = true) {
  $('#status').hidden = !t;
  $('#status-text').textContent = t || '';
  $('#status .spin').hidden = !spin;
}
function watch(entry) {
  if (s) leave();
  s = { entry, tries: 0, jb: 0, since: Date.now(), freezes: 0, frozen: 0, lost: 0 };
  log(`assistindo ${entry.name} (${entry.title || ''}, ${entry.width}x${entry.height}@${entry.fps})`);
  $('#w-name').textContent = entry.name;
  $('#w-title').textContent = entry.title || '';
  $('#w-info').textContent = '';
  $('#home').hidden = true;
  $('#watch').hidden = false;
  setStatus('Conectando…');
  native.keepAwake(true);
  full = true;
  native.setFullscreen(true);
  pipReady();
  showCtl();
  connect(s);
}
function drop(x) {
  if (x.rtc) { x.rtc.onconnectionstatechange = null; x.rtc.close(); x.rtc = null; }
  if (x.ws) { x.ws.onclose = null; x.ws.close(); x.ws = null; }
}
function leave() {
  if (!s) return;
  s.closed = true;
  log(`RESUMO ${s.entry.name}: assistiu ${((Date.now() - s.since) / 60000).toFixed(1)} min, ${s.freezes} travadas (${s.frozen.toFixed(1)} s), ${s.lost} pacotes perdidos`);
  clearTimeout(s.timer);
  drop(s);
  s = null;
  canPoint = false;
  renderPoint();
  $('#light').hidden = true;
  document.querySelectorAll('.mark').forEach((m) => m.remove());
  video.srcObject = audio.srcObject = null;
  native.keepAwake(false);
  native.pipReady(false, 0, 0);
  native.setFullscreen(false);
  $('#watch').hidden = true;
  $('#home').hidden = false;
}
function ended(x) {
  log(`${x.entry.name}: a transmissão terminou`);
  drop(x);
  video.srcObject = audio.srcObject = null;
  setStatus('A transmissão terminou.', false);
  x.timer = setTimeout(() => { if (s === x) leave(); }, 2500);
}
function retry(x) {
  if (x.closed || s !== x) return;
  drop(x);
  if (++x.tries > 6 && !live.some((a) => a.id === x.entry.id)) { ended(x); return; }
  log(`${x.entry.name}: conexão caiu, tentativa ${x.tries}`);
  setStatus(x.seen ? 'Reconectando…' : 'Conectando…');
  x.timer = setTimeout(() => connect(x), 1500);
}
async function connect(x) {
  if (!pc) return;
  const r = await dial(pc, { type: 'hello', key: keys[pc.id] || '' });
  if (x.closed || s !== x) { if (r.ws) r.ws.close(); return; }
  if (!r.ok) { retry(x); return; }
  const ws = x.ws = r.ws;
  const rtc = x.rtc = new RTCPeerConnection({ iceServers: [] });
  rtc.ontrack = (e) => {
    try { e.receiver.jitterBufferTarget = x.jb; } catch {}
    // Separados, como no PC: a imagem não espera o som.
    (e.track.kind === 'video' ? video : audio).srcObject = new MediaStream([e.track]);
  };
  x.last = null;
  rtc.onconnectionstatechange = () => {
    log(`${x.entry.name}: vídeo ${rtc.connectionState}`);
    if (rtc.connectionState === 'connected') { x.tries = 0; x.last = { timestamp: Date.now() }; }
    if (rtc.connectionState === 'failed') retry(x);
  };
  ws.onclose = () => retry(x);
  ws.onmessage = async (ev) => {
    const m = JSON.parse(ev.data);
    if (m.type === 'end') ended(x);
    else if (m.type === 'net') hold(x, m.rtt);
    else if (m.type === 'pointing') { canPoint = m.on === true; renderPoint(); }
    else if (m.type === 'point') drawMark(m.name || 'Alguém', m.x, m.y);
    else if (m.type === 'lane') setLight(x, m.light);
    else if (m.type === 'offer') {
      canPoint = m.pointing === true;
      renderPoint();
      setLight(x, m.light === true);
      try {
        await rtc.setRemoteDescription({ type: 'offer', sdp: m.sdp });
        const a = await rtc.createAnswer();
        a.sdp = stereo(a.sdp);
        await rtc.setLocalDescription(a);
        ws.send(JSON.stringify({ type: 'answer', sdp: rtc.localDescription.sdp }));
      } catch (e) { log('erro na oferta: ' + e.message); }
    }
  };
  ws.send(JSON.stringify({ type: 'watch', id: x.entry.id }));
}
function setLight(x, on) {
  if (on !== !$('#light').hidden) log(`${x.entry.name}: versão ${on ? 'leve' : 'normal'}`);
  $('#light').hidden = !on;
}
// Ping alto entre o PC e o amigo: segura um pouco o vídeo e o som para dar
// tempo de reenviar o que se perdeu (mesma regra do Tela do PC).
function hold(x, rtt) {
  x.rtt = rtt;
  let t = x.jb;
  if (rtt >= 150) t = Math.min(500, rtt + 60);
  else if (rtt < 80) t = 0;
  if (Math.abs(t - x.jb) < 40) return;
  x.jb = t;
  log(t ? `${x.entry.name}: ping ${rtt} ms entre o PC e ele: segurando o vídeo ${t} ms` : `${x.entry.name}: ping voltou a ${rtt} ms`);
  if (x.rtc) for (const r of x.rtc.getReceivers()) { try { r.jitterBufferTarget = t; } catch {} }
}
function stereo(sdp) {
  const m = sdp.match(/a=rtpmap:(\d+) opus\/48000\/2/i);
  return m ? sdp.replace(new RegExp(`a=fmtp:${m[1]} ([^\r\n]*)`), (l, p) => (p.includes('stereo=1') ? l : `a=fmtp:${m[1]} ${p};stereo=1`)) : sdp;
}
video.addEventListener('playing', () => { if (s) { s.seen = true; setStatus(''); } });
setInterval(async () => {
  if (!s || !s.rtc || s.rtc.connectionState !== 'connected') return;
  const st = await s.rtc.getStats();
  st.forEach((r) => { if (r.type === 'inbound-rtp' && r.kind === 'video' && r.frameWidth) $('#w-info').textContent = `${r.frameHeight}p · ${Math.round(r.framesPerSecond || 0)} fps`; });
}, 1000);

// A cada 10 s, como o vídeo está chegando (para o relatório).
setInterval(async () => {
  const x = s;
  if (!x || !x.rtc || x.rtc.connectionState !== 'connected') return;
  let v = null, wifi = null;
  (await x.rtc.getStats()).forEach((r) => {
    if (r.type === 'inbound-rtp' && r.kind === 'video') v = r;
    if (r.type === 'candidate-pair' && r.nominated && r.currentRoundTripTime != null) wifi = Math.round(r.currentRoundTripTime * 1000);
  });
  if (!v || s !== x) return;
  const o = x.last;
  x.last = v;
  if (!o || v.timestamp <= o.timestamp) return;
  const sec = (v.timestamp - o.timestamp) / 1000;
  const d = (k) => (v[k] || 0) - (o[k] || 0);
  x.freezes += d('freezeCount'); x.frozen += d('totalFreezesDuration'); x.lost += Math.max(0, d('packetsLost'));
  log(`${x.entry.name}: ${(d('framesDecoded') / sec).toFixed(1)} quadros/s, ${v.frameWidth}x${v.frameHeight}, ${Math.round((d('bytesReceived') * 8) / sec / 1000)} kbps`
    + `, perdidos ${d('packetsLost')}, reenvios ${d('nackCount')}, pedidos de keyframe ${d('pliCount')}, descartados ${d('framesDropped')}`
    + `, travadas ${d('freezeCount')} (${d('totalFreezesDuration').toFixed(2)} s), decodificar ${d('framesDecoded') ? ((d('totalDecodeTime') * 1000) / d('framesDecoded')).toFixed(1) : '?'} ms`
    + `, ping do Wi-Fi ${wifi ?? '?'} ms, ping PC-amigo ${x.rtt ?? '?'} ms, ${v.decoderImplementation || '?'}${inPip ? ', janela flutuante' : ''}`);
}, 10000);

// ---------- apontar na tela do amigo ----------
let canPoint = false, pointMode = false;
function renderPoint() {
  if (!s || !canPoint) pointMode = false;
  $('#btn-point').hidden = !canPoint;
  $('#point-hint').hidden = $('#btn-point-off').hidden = !pointMode;
  $('#ctl').hidden = pointMode; // os botões não cobrem o vídeo enquanto aponta
  if (pointMode) placeStop();
}
// O X de sair fica na faixa preta, fora do vídeo. Se não há faixa onde ele caiba,
// fica num canto de cima e foge para o outro quando se aponta daquele lado:
// assim nenhum pedaço do vídeo fica sem poder apontar.
const STOP = 44;
let stopLeft = false;
function placeStop() {
  const b = videoBox(), w = video.clientWidth, h = video.clientHeight;
  let x = stopLeft ? 10 : w - STOP - 10, y = 10;
  if (b.x >= STOP) { x = w - b.x + (b.x - STOP) / 2; y = Math.min(24, h - STOP); }
  else if (b.y >= STOP) { x = (w - STOP) / 2; y = h - b.y + (b.y - STOP) / 2; }
  $('#btn-point-off').style.left = `${x}px`;
  $('#btn-point-off').style.top = `${y}px`;
}
addEventListener('resize', () => { if (pointMode) placeStop(); });
video.addEventListener('resize', () => { if (pointMode) placeStop(); });
$('#btn-point').onclick = () => { pointMode = true; renderPoint(); };
$('#btn-point-off').onclick = () => { pointMode = false; renderPoint(); showCtl(); };
// Mesma cor para a mesma pessoa em todo lugar (igual ao apontar.js do PC).
const MARK_COLORS = ['#ff2e88', '#2de2e6', '#ffd23f', '#8fe36b', '#ff6a2b', '#b388ff'];
function markColor(name) {
  let h = 0;
  for (const c of name) h = (h * 31 + c.codePointAt(0)) >>> 0;
  return MARK_COLORS[h % MARK_COLORS.length];
}
// Onde o vídeo aparece na tela (sobram faixas pretas nas bordas).
function videoBox() {
  const w = video.clientWidth, h = video.clientHeight;
  const k = Math.min(w / (video.videoWidth || w), h / (video.videoHeight || h));
  const bw = (video.videoWidth || w) * k, bh = (video.videoHeight || h) * k;
  return { x: (w - bw) / 2, y: (h - bh) / 2, w: bw, h: bh };
}
let marks = [];
function drawMark(name, x, y) {
  if (!s) return;
  const b = videoBox();
  const m = document.createElement('div');
  m.className = 'mark';
  m.innerHTML = '<i></i><b></b>';
  m.lastChild.textContent = name;
  m.style.left = `${b.x + x * b.w}px`;
  m.style.top = `${b.y + y * b.h}px`;
  m.style.setProperty('--c', markColor(name));
  marks = marks.filter((o) => { if (o.name === name) o.m.remove(); return o.m.isConnected; });
  marks.push({ name, m });
  $('#watch').append(m);
  setTimeout(() => m.remove(), 2400);
}
video.addEventListener('click', (e) => {
  if (!pointMode || !s || !s.ws || s.ws.readyState !== WebSocket.OPEN) return;
  const r = video.getBoundingClientRect(), b = videoBox();
  const x = (e.clientX - r.left - b.x) / b.w, y = (e.clientY - r.top - b.y) / b.h;
  if (x < 0 || x > 1 || y < 0 || y > 1) return;
  s.ws.send(JSON.stringify({ type: 'point', x, y }));
  drawMark(`${pc.name} (celular)`, x, y);
  stopLeft = e.clientX - r.left > video.clientWidth / 2;
  placeStop();
});

// ---------- janela flutuante ----------
let inPip = false;
const canPip = native.hasPip();
$('#btn-pip').hidden = $('#set-pip-box').hidden = !canPip;
$('#set-pip').checked = load('pipAuto', true);
$('#set-pip').onchange = () => save('pipAuto', $('#set-pip').checked);
function pipReady() { if (s && canPip) native.pipReady(load('pipAuto', true), video.videoWidth, video.videoHeight); }
video.addEventListener('resize', pipReady);
$('#btn-pip').onclick = () => native.pip();

// ---------- controles do vídeo ----------
let ctlTimer = null;
let full = true;
function showCtl() {
  $('#ctl').classList.remove('off');
  clearTimeout(ctlTimer);
  ctlTimer = setTimeout(() => $('#ctl').classList.add('off'), 3000);
}
$('#ctl').addEventListener('click', (e) => {
  if (e.target.closest('button')) { showCtl(); return; }
  if ($('#ctl').classList.contains('off')) showCtl(); else $('#ctl').classList.add('off');
});
$('#btn-back').onclick = leave;
$('#btn-full').onclick = () => { full = !full; native.setFullscreen(full); };
function setMuted(m) { audio.muted = m; $('#watch').classList.toggle('muted', m); save('muted', m); }
$('#btn-mute').onclick = () => setMuted(!audio.muted);
setMuted(load('muted', false));

// ---------- avisos do app ----------
window.goBack = () => {
  if (pointMode) { $('#btn-point-off').click(); return true; }
  if (s) { leave(); return true; }
  if (screen === 'set') { closeSet(); return true; }
  if (screen === 'code') { $('#btn-code-back').click(); return true; }
  return false;
};
window.fromApp = (type, d) => {
  if (type === 'pc') onFound(d);
  else if (type === 'find-end') onFindEnd();
  else if (type === 'pause') {
    paused = true;
    opening++;
    if (s) { clearTimeout(s.timer); drop(s); }
    if (ctl) { ctl.onclose = null; ctl.close(); ctl = null; }
  } else if (type === 'resume' && paused) {
    paused = false;
    if (screen !== 'code') { if (pc) open(pc); else find(); }
    if (s) { setStatus('Reconectando…'); connect(s); }
    checkIfDue();
  } else if (type === 'pip-on' || type === 'pip-off') {
    inPip = type === 'pip-on';
    document.body.classList.toggle('pip', inPip);
    if (inPip) { pointMode = false; renderPoint(); }
    if (!inPip && s) showCtl();
  } else if (type === 'pip-closed') leave();
  else if (type === 'pip-denied') {
    log('ATENÇÃO: o Android não abriu a janela flutuante');
    setStatus('Janela flutuante desligada. Libere em: Configurações do Android, Apps, Tela, Picture-in-picture.', false);
    setTimeout(() => { if (s && s.seen) setStatus(''); }, 5000);
  } else if (type === 'report-error') $('#report-msg').textContent = 'Não deu para salvar o relatório.';
  else if (type === 'update') {
    $('#check-msg').textContent = d.error || (d.version ? `Tela ${d.version} disponível: toque em Atualizar, no alto.` : 'Você já está na versão mais nova.');
    if (d.version) { $('#update-text').textContent = `Tela ${d.version} disponível`; $('#update').hidden = false; }
  } else if (type === 'update-progress') {
    const b = $('#btn-update');
    b.disabled = !d.error;
    if (d.error) { $('#update-text').textContent = d.error; b.textContent = 'Tentar de novo'; b.hidden = false; }
    else { b.hidden = true; $('#update-text').textContent = d.ask ? 'Confirme no aviso do Android. O Tela fecha sozinho; é só abrir de novo.' : d.installing ? 'Instalando… o Tela fecha sozinho; é só abrir de novo.' : `Baixando… ${d.pct}%`; }
  }
};
// ---------- configurações ----------
// Os temas do Tela do PC. sky: amostra; bg/bg2: fundo; on: letra sobre a cor forte.
const THEMES = {
  sunset: ['Pôr do sol', '#140b26', '#4a1444', '#0b0617', '#f3ecff', '#b9a8d8', '#ff2e88', '90deg, #ff2e88, #ff6a3d 55%, #ffc23f', '#fff', '#2a0d55, #c8256f 55%, #ffb04a'],
  neon: ['Neon', '#060a1f', '#12124f', '#03050f', '#e8f3ff', '#9fb3d9', '#2de2e6', '90deg, #2de2e6, #7b5cff 55%, #ff2bd6', '#fff', '#03050f, #1a1466 55%, #2de2e6'],
  classic: ['Clássico', '#313338', '#2b2d31', '#1e1f22', '#f2f3f5', '#b5bac1', '#7983f5', '90deg, #5865f2, #5865f2', '#fff', '#1e1f22, #313338 60%, #5865f2'],
  aurora: ['Aurora', '#07142a', '#0b3b40', '#040a17', '#e8fff8', '#9dbfc4', '#4ef2b5', '90deg, #4ef2b5, #40c8ff 60%, #a58bff', '#04231c', '#07142a, #14626a 50%, #4ef2b5'],
  oceano: ['Oceano', '#06304f', '#021320', '#021320', '#e8f8ff', '#9cc4d9', '#3ecfff', '90deg, #6ee7ff, #3ecfff 45%, #2be0c8', '#02222f', '#2a9fd6, #0b4f7a 35%, #021320'],
  sakura: ['Sakura', '#2a1838', '#6b3a66', '#1a0e24', '#fff2f8', '#dcb9cf', '#ff8fc3', '90deg, #ff8fc3, #ffb7d5 50%, #c9a7ff', '#3a1230', '#3a1f4d, #8a4683 50%, #f2a7c3'],
  grafite: ['Grafite', '#121318', '#1d1b2e', '#0b0c10', '#ececf3', '#9a9cab', '#8b7bff', '90deg, #a597ff, #7c9bff 50%, #4fd1ff', '#10101c', '#0b0c10, #2a2b36 60%, #8b7bff'],
  floresta: ['Floresta', '#0b1a15', '#17402b', '#050f0b', '#eafff2', '#9fbfaf', '#8fe36b', '90deg, #8fe36b, #c9e85a 50%, #ffd166', '#10240c', '#0b1a15, #1f5a3a 55%, #8fe36b'],
  vulcao: ['Vulcão', '#1a0b08', '#541a0c', '#0d0504', '#fff0ea', '#d1a99b', '#ff6a2b', '90deg, #ff3d2e, #ff6a2b 50%, #ffb347', '#fff', '#1a0b08, #8a1f10 60%, #ffb347'],
  galaxia: ['Galáxia', '#0b0820', '#2c1a5e', '#050312', '#f0ecff', '#aaa3d1', '#b388ff', '90deg, #6ec8ff, #b388ff 50%, #ff7ad9', '#160c33', '#050312, #3b2380 55%, #ff7ad9'],
  chuva: ['Chuva', '#0d0818', '#2b1240', '#07060f', '#f3e9ff', '#b3a3c9', '#ff3d9a', '90deg, #ff3d9a, #c34bff 50%, #2de2e6', '#fff', '#07060f, #4a1a66 60%, #2de2e6'],
  pixel: ['Pixel', '#1b1444', '#3a2380', '#0e0b29', '#f4f0ff', '#a99fd6', '#ffd23f', '#ffd23f, #ffd23f', '#1b1444', '#1b1444, #5a35b0 60%, #ffd23f'],
};
function applyTheme(id) {
  const t = THEMES[id] || THEMES.sunset;
  const css = document.documentElement.style;
  ['--bg', '--bg2', '--field', '--text', '--muted', '--brand'].forEach((k, i) => css.setProperty(k, t[i + 1]));
  css.setProperty('--sunset', `linear-gradient(${t[7]})`);
  css.setProperty('--on', t[8]);
  native.setColors(t[1], t[2]);
  for (const b of $('#themes').children) b.classList.toggle('sel', b.dataset.id === (THEMES[id] ? id : 'sunset'));
}
$('#themes').append(...Object.entries(THEMES).map(([id, t]) => {
  const b = document.createElement('button');
  b.dataset.id = id;
  b.innerHTML = '<i></i><span></span>';
  b.firstChild.style.background = `linear-gradient(${t[9]})`;
  b.lastChild.textContent = t[0];
  b.onclick = () => { save('theme', id); applyTheme(id); };
  return b;
}));
applyTheme(load('theme', 'sunset'));

let back = 'live'; // para onde o "Voltar" leva
$('#btn-set').onclick = () => { back = screen; $('#check-msg').textContent = ''; show('set'); scrollTo(0, 0); };
function closeSet() {
  if (back === 'live' && !ctl) back = 'find';
  if (back === 'find') { if (pc && keys[pc.id]) { show('find'); open(pc); } else find(); } else show(back);
}
$('#btn-set-back').onclick = closeSet;
$('#btn-report').onclick = () => native.report();
$('#btn-check').onclick = () => { $('#check-msg').textContent = 'Procurando…'; checkUpdate(); };
addEventListener('error', (e) => log(`erro na página: ${e.message} (linha ${e.lineno})`));
addEventListener('unhandledrejection', (e) => log(`erro na página: ${e.reason && e.reason.message}`));

let lastCheck = 0;
function checkUpdate() { lastCheck = Date.now(); native.checkUpdate(); }
// De quanto em quanto tempo procurar, como no PC: horas; 0 = só ao abrir o app;
// -1 = nunca (só pelo botão). Em segundo plano o Android para a página, então a
// conta também é feita quando a pessoa volta para o app.
const HOURS = [-1, 0, 1, 3, 6, 12, 24];
const updateHours = () => { const h = load('updateHours', 6); return HOURS.includes(h) ? h : 6; };
function checkIfDue() { if (updateHours() > 0 && !paused && Date.now() - lastCheck >= updateHours() * 3600e3) checkUpdate(); }
setInterval(checkIfDue, 60e3);
$('#set-hours').value = String(updateHours());
$('#set-hours').onchange = () => { save('updateHours', Number($('#set-hours').value)); checkIfDue(); };
$('#btn-update').onclick = () => native.installUpdate();
$('#foot').textContent = `Tela ${native.version()}`;

log(`===== Tela ${native.version()} aberto · ${native.device()}`);
if (updateHours() !== -1) checkUpdate();
if (pc && keys[pc.id]) { $('#btn-pc').textContent = `PC de ${pc.name}`; open(pc); } else find();
