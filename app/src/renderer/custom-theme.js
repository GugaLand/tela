// Cores do tema "Personalizado".
// A pessoa escolhe 3 cores (fundo, destaque e destaque 2) e um fundo animado;
// daqui saem todas as variáveis que os temas extras usam (body.theme-var).
// O fundo é sempre puxado para o escuro e os destaques para o claro, para as
// letras continuarem legíveis com qualquer cor escolhida.
// Usado pela tela (window.TelaCustomTheme) e pelo main.js (barra de título).
(function (root) {
  const DEFAULT = { bg: '#14122b', accent: '#ff5fa2', accent2: '#47e5bc', scene: 'blobs' };
  const SCENES = ['blobs', 'stars', 'sparks', 'bubbles', 'petals', 'none'];
  const HEX = /^#[0-9a-f]{6}$/;

  // Aceita só o formato #rrggbb e as cenas conhecidas; o resto volta ao padrão.
  function normalize(ct) {
    const src = ct && typeof ct === 'object' ? ct : {};
    const out = {};
    for (const k of ['bg', 'accent', 'accent2']) {
      const v = typeof src[k] === 'string' ? src[k].trim().toLowerCase() : '';
      out[k] = HEX.test(v) ? v : DEFAULT[k];
    }
    out.scene = SCENES.includes(src.scene) ? src.scene : DEFAULT.scene;
    return out;
  }

  const toRgb = (h) => { const n = parseInt(h.slice(1), 16); return [(n >> 16) & 255, (n >> 8) & 255, n & 255]; };
  const toHex = (rgb) => '#' + rgb.map((v) => Math.round(Math.max(0, Math.min(255, v))).toString(16).padStart(2, '0')).join('');
  const mix = (a, b, t) => a.map((v, i) => v + (b[i] - v) * t);
  const csv = (rgb) => rgb.map((v) => Math.round(v)).join(', ');

  function toHsl([r, g, b]) {
    r /= 255; g /= 255; b /= 255;
    const max = Math.max(r, g, b), min = Math.min(r, g, b), l = (max + min) / 2;
    if (max === min) return [0, 0, l];
    const d = max - min;
    const s = l > 0.5 ? d / (2 - max - min) : d / (max + min);
    let h = max === r ? (g - b) / d + (g < b ? 6 : 0) : max === g ? (b - r) / d + 2 : (r - g) / d + 4;
    return [h / 6, s, l];
  }
  function fromHsl([h, s, l]) {
    if (!s) return [l * 255, l * 255, l * 255];
    const q = l < 0.5 ? l * (1 + s) : l + s - l * s, p = 2 * l - q;
    const f = (t) => {
      t = (t + 1) % 1;
      if (t < 1 / 6) return p + (q - p) * 6 * t;
      if (t < 1 / 2) return q;
      if (t < 2 / 3) return p + (q - p) * (2 / 3 - t) * 6;
      return p;
    };
    return [f(h + 1 / 3) * 255, f(h) * 255, f(h - 1 / 3) * 255];
  }
  // prende a luminosidade (L do HSL) entre lo e hi
  function clampL(hex, lo, hi) {
    const [h, s, l] = toHsl(toRgb(hex));
    return fromHsl([h, s, Math.max(lo, Math.min(hi, l))]);
  }

  // Todas as cores derivadas das 3 escolhidas.
  function derive(ct) {
    const c = normalize(ct);
    const bg = clampL(c.bg, 0.04, 0.2);
    const accent = clampL(c.accent, 0.5, 0.8);
    const accent2 = clampL(c.accent2, 0.5, 0.8);
    const white = [255, 255, 255], black = [0, 0, 0];
    const deep = mix(bg, black, 0.5);
    const panel = mix(bg, white, 0.04);
    const modalTop = mix(mix(bg, white, 0.06), accent, 0.08);
    const text = mix(white, accent, 0.06);
    const muted = mix(mix(white, bg, 0.38), accent, 0.08);
    const skyTop = mix(bg, black, 0.55);
    const skyBottom = mix(mix(bg, white, 0.05), accent, 0.22);
    return {
      scene: c.scene,
      bg: toHex(bg), bar: toHex(deep), symbols: toHex(text),
      swatch: `linear-gradient(135deg, ${toHex(bg)} 0%, ${toHex(bg)} 35%, ${toHex(accent)} 70%, ${toHex(accent2)} 100%)`,
      vars: {
        '--bg': toHex(bg),
        '--bg-2': `rgba(${csv(bg)}, .8)`,
        '--bg-3': toHex(deep),
        '--bg-hover': `rgba(${csv(accent)}, .14)`,
        '--line': 'rgba(255, 255, 255, .12)',
        '--text': toHex(text),
        '--text-strong': '#ffffff',
        '--muted': toHex(muted),
        '--brand': toHex(accent),
        '--brand-hover': toHex(mix(accent, white, 0.2)),
        '--sun-1': toHex(mix(accent2, white, 0.6)),
        '--sun-2': toHex(accent2),
        '--sun-3': toHex(accent),
        '--sunset': `linear-gradient(90deg, ${toHex(accent)} 0%, ${toHex(accent2)} 100%)`,
        '--accent': toHex(accent),
        '--accent-rgb': csv(accent),
        '--accent2-rgb': csv(accent2),
        '--deep-rgb': csv(deep),
        '--panel-rgb': csv(panel),
        '--modal-top': toHex(modalTop),
        '--sky': `linear-gradient(180deg, ${toHex(skyTop)} 0%, ${toHex(bg)} 55%, ${toHex(skyBottom)} 100%)`,
        '--preview': `radial-gradient(circle at 25% 30%, rgba(${csv(accent)}, .6), transparent 50%), ` +
          `radial-gradient(circle at 80% 80%, rgba(${csv(accent2)}, .45), transparent 50%), ${toHex(panel)}`,
      },
    };
  }

  // Cores sorteadas que combinam: fundo escuro e dois destaques de tons diferentes.
  function random() {
    const h = Math.random();
    const h2 = (h + 0.3 + Math.random() * 0.4) % 1;
    const hb = (h + 0.55 + Math.random() * 0.2) % 1;
    return {
      bg: toHex(fromHsl([hb, 0.35 + Math.random() * 0.3, 0.09 + Math.random() * 0.06])),
      accent: toHex(fromHsl([h, 0.8 + Math.random() * 0.2, 0.62])),
      accent2: toHex(fromHsl([h2, 0.75 + Math.random() * 0.25, 0.64])),
    };
  }

  const api = { DEFAULT, SCENES, normalize, derive, random };
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  else root.TelaCustomTheme = api;
})(this);
