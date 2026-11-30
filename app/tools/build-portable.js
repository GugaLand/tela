'use strict';
// Gera dist/Tela.exe (portátil) a partir de dist/win-unpacked usando o NSIS
// que o electron-builder já baixou. Ver tools/portable.nsi.
const fs = require('fs');
const path = require('path');
const { execFileSync } = require('child_process');

const appDir = path.join(__dirname, '..');
const dist = path.join(appDir, '..', 'dist');
const pkg = require(path.join(appDir, 'package.json'));

function findMakensis() {
  const cache = path.join(process.env.LOCALAPPDATA, 'electron-builder', 'Cache');
  for (const d of fs.readdirSync(cache).filter((n) => n.startsWith('nsis-') && !n.startsWith('nsis-resources'))) {
    for (const sub of fs.readdirSync(path.join(cache, d))) {
      const exe = path.join(cache, d, sub, 'makensis.exe');
      if (fs.existsSync(exe)) return exe;
    }
  }
  throw new Error('makensis.exe não encontrado (rode o electron-builder uma vez antes)');
}

const unpacked = path.join(dist, 'win-unpacked');
if (!fs.existsSync(path.join(unpacked, 'Tela.exe'))) throw new Error('dist/win-unpacked/Tela.exe não existe');

const stamp = new Date().toISOString().replace(/[-:T]/g, '').slice(0, 12); // AAAAMMDDhhmm
const buildId = `${pkg.version}-${stamp}`;
const out = path.join(dist, 'Tela.exe');
const makensis = findMakensis();
console.log(`makensis: ${makensis}\nversão: ${buildId}`);
execFileSync(makensis, [
  '-V2', '-INPUTCHARSET', 'UTF8',
  `-DOUT_FILE=${out}`,
  `-DAPP_DIR=${unpacked}`,
  `-DICON=${path.join(appDir, 'build', 'icon.ico')}`,
  `-DSPLASH=${path.join(appDir, 'build', 'splash.bmp')}`,
  `-DVERSION=${pkg.version}`,
  `-DBUILD_ID=${buildId}`,
  `-DCOMPRESSOR=${process.env.TELA_COMPRESSOR || 'zlib'}`,
  path.join(__dirname, 'portable.nsi'),
], { stdio: 'inherit' });
console.log(`pronto: ${out} (${(fs.statSync(out).size / 1048576).toFixed(1)} MB)`);
