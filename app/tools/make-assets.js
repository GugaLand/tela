'use strict';
// Gera build/icon.ico e build/splash.bmp desenhando HTML/SVG no próprio Electron.
// Uso: electron tools/make-assets.js
const { app, BrowserWindow } = require('electron');
const fs = require('fs');
const path = require('path');

const out = path.join(__dirname, '..', 'build');

const ICON_SVG = `
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 256 256" width="256" height="256">
  <defs>
    <linearGradient id="bg" x1="0" y1="0" x2="0" y2="1">
      <stop offset="0" stop-color="#2a0d55"/><stop offset=".55" stop-color="#c8256f"/><stop offset="1" stop-color="#ff8a3d"/>
    </linearGradient>
    <linearGradient id="sun" x1="0" y1="0" x2="0" y2="1">
      <stop offset="0" stop-color="#ffe259"/><stop offset=".5" stop-color="#ff8a3d"/><stop offset="1" stop-color="#ff2e88"/>
    </linearGradient>
    <clipPath id="screen"><rect x="58" y="76" width="140" height="84" rx="6"/></clipPath>
  </defs>
  <rect x="8" y="8" width="240" height="240" rx="56" fill="url(#bg)"/>
  <rect x="44" y="62" width="168" height="112" rx="14" fill="#fff"/>
  <g clip-path="url(#screen)">
    <rect x="58" y="76" width="140" height="84" fill="#2a0d55"/>
    <circle cx="128" cy="140" r="40" fill="url(#sun)"/>
    <rect x="58" y="134" width="140" height="4" fill="#2a0d55"/>
    <rect x="58" y="143" width="140" height="5" fill="#2a0d55"/>
    <rect x="58" y="152" width="140" height="8" fill="#2a0d55"/>
  </g>
  <rect x="112" y="174" width="32" height="20" fill="#fff"/>
  <rect x="84" y="192" width="88" height="14" rx="7" fill="#fff"/>
  <circle cx="186" cy="88" r="20" fill="#ff2e63" stroke="#fff" stroke-width="7"/>
</svg>`;

const SPLASH_HTML = `<!doctype html><html><body style="margin:0;width:480px;height:270px;overflow:hidden;
  background:linear-gradient(180deg,#120926 0%,#2a0d55 35%,#8a1f6e 65%,#ff6a5c 85%,#ffb04a 100%);
  display:grid;place-items:center;font-family:Bahnschrift,'Segoe UI',sans-serif">
  <div style="display:grid;justify-items:center;gap:10px">
    <div style="width:96px;height:96px;filter:drop-shadow(0 6px 18px rgba(11,6,23,.6))">${ICON_SVG.replace('width="256" height="256"', 'width="96" height="96"')}</div>
    <div style="font-size:46px;font-weight:800;font-style:italic;font-stretch:condensed;letter-spacing:1px;line-height:1;
      background:linear-gradient(90deg,#ff2e88,#ff6a3d 55%,#ffc23f);-webkit-background-clip:text;color:transparent;
      filter:drop-shadow(0 2px 0 rgba(11,6,23,.7))">TELA</div>
    <div style="color:#fff;font-size:15px;font-style:italic;text-transform:uppercase;letter-spacing:2px;opacity:.9">Abrindo…</div>
  </div></body></html>`;

async function render(html, w, h) {
  const win = new BrowserWindow({ width: w, height: h, show: false, frame: false, transparent: true,
    useContentSize: true, webPreferences: { offscreen: true } });
  const tmp = path.join(app.getPath('temp'), `tela-asset-${w}x${h}.html`);
  fs.writeFileSync(tmp, '<!doctype html><meta charset="utf-8"><style>html,body{margin:0;overflow:hidden}'
    + '::-webkit-scrollbar{display:none}svg{display:block}</style>' + html);
  await win.loadFile(tmp);
  await new Promise((r) => setTimeout(r, 400));
  const img = await win.webContents.capturePage({ x: 0, y: 0, width: w, height: h });
  win.destroy();
  return img;
}

// ICO com imagens PNG dentro (suportado desde o Windows Vista).
function makeIco(pngs) {
  const header = Buffer.alloc(6);
  header.writeUInt16LE(0, 0); header.writeUInt16LE(1, 2); header.writeUInt16LE(pngs.length, 4);
  const dir = Buffer.alloc(16 * pngs.length);
  let offset = 6 + dir.length;
  pngs.forEach(({ size, data }, i) => {
    const o = i * 16;
    dir.writeUInt8(size >= 256 ? 0 : size, o);
    dir.writeUInt8(size >= 256 ? 0 : size, o + 1);
    dir.writeUInt8(0, o + 2); dir.writeUInt8(0, o + 3);
    dir.writeUInt16LE(1, o + 4); dir.writeUInt16LE(32, o + 6);
    dir.writeUInt32LE(data.length, o + 8); dir.writeUInt32LE(offset, o + 12);
    offset += data.length;
  });
  return Buffer.concat([header, dir, ...pngs.map((p) => p.data)]);
}

// BMP 24 bits (o que a tela de abertura do instalador aceita).
function makeBmp(img) {
  const { width: w, height: h } = img.getSize();
  const bgra = img.toBitmap();
  const rowSize = Math.ceil((w * 3) / 4) * 4;
  const pixels = Buffer.alloc(rowSize * h);
  for (let y = 0; y < h; y++) {
    for (let x = 0; x < w; x++) {
      const src = (y * w + x) * 4;
      const dst = (h - 1 - y) * rowSize + x * 3; // BMP é de baixo para cima
      pixels[dst] = bgra[src]; pixels[dst + 1] = bgra[src + 1]; pixels[dst + 2] = bgra[src + 2];
    }
  }
  const header = Buffer.alloc(54);
  header.write('BM', 0);
  header.writeUInt32LE(54 + pixels.length, 2);
  header.writeUInt32LE(54, 10);
  header.writeUInt32LE(40, 14);
  header.writeInt32LE(w, 18); header.writeInt32LE(h, 22);
  header.writeUInt16LE(1, 26); header.writeUInt16LE(24, 28);
  header.writeUInt32LE(pixels.length, 34);
  return Buffer.concat([header, pixels]);
}

app.disableHardwareAcceleration();
app.on('window-all-closed', () => {}); // não encerrar entre uma imagem e outra
app.whenReady().then(async () => {
  fs.mkdirSync(out, { recursive: true });
  const base = await render(`<html><body style="margin:0;background:transparent">${ICON_SVG}</body></html>`, 256, 256);
  const pngs = [256, 128, 64, 48, 32, 24, 16].map((size) => ({
    size, data: (size === 256 ? base : base.resize({ width: size, height: size, quality: 'best' })).toPNG(),
  }));
  fs.writeFileSync(path.join(out, 'icon.ico'), makeIco(pngs));
  fs.writeFileSync(path.join(out, 'icon.png'), pngs[0].data);
  const splash = await render(SPLASH_HTML, 480, 270);
  fs.writeFileSync(path.join(out, 'splash.bmp'), makeBmp(splash));
  console.log('ok: build/icon.ico, build/icon.png, build/splash.bmp');
  app.quit();
});
