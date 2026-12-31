'use strict';
// Cada pessoa tem sempre a mesma cor, no PC de quem transmite e no de quem assiste.
const MARK_COLORS = ['#ff2e88', '#2de2e6', '#ffd23f', '#8fe36b', '#ff6a2b', '#b388ff'];
function markColor(name) {
  let h = 0;
  for (const c of name) h = (h * 31 + c.codePointAt(0)) >>> 0;
  return MARK_COLORS[h % MARK_COLORS.length];
}
// Na janelinha: mostra de novo do começo, no centro dela.
function mark(name) { // eslint-disable-line no-unused-vars
  const m = document.getElementById('m');
  m.style.left = '50%';
  m.style.top = '50%';
  m.style.setProperty('--c', markColor(name));
  m.querySelector('b').textContent = name;
  const again = m.cloneNode(true); // recomeça a animação
  m.replaceWith(again);
}
