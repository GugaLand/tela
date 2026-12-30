'use strict';
// Gera dist/Tela.apk sem Gradle: aapt2 (recursos), javac, d8 (bytecode do
// Android), zipalign e apksigner. A versão é a mesma do Tela do PC.
//
//   node android/build.js
//
// TELA_ANDROID: pasta com jdk/ e sdk/ (padrão: %USERPROFILE%\android-build).
// TELA_CHAVE:   pasta da chave de assinatura (padrão: %USERPROFILE%\.tela-chave).
//               Sem a MESMA chave, os celulares recusam as próximas atualizações.
const fs = require('fs');
const os = require('os');
const path = require('path');
const { execFileSync } = require('child_process');

const here = __dirname;
const tools = process.env.TELA_ANDROID || path.join(os.homedir(), 'android-build');
const keyDir = process.env.TELA_CHAVE || path.join(os.homedir(), '.tela-chave');
const jdk = path.join(tools, 'jdk', 'bin');
const bt = path.join(tools, 'sdk', 'build-tools', 'cur');
const jar = path.join(tools, 'sdk', 'platforms', 'cur', 'android.jar');
// TELA_VERSAO: só para APK de teste (menor que a próxima release, para ele se atualizar).
const version = process.env.TELA_VERSAO || require('../app/package.json').version;
const [a, b, c] = version.split('.').map(Number);
const code = a * 10000 + b * 100 + c;

const run = (exe, args) => execFileSync(exe, args, { stdio: 'inherit' });
const java = (jarFile, main, args) => run(path.join(jdk, 'java.exe'), ['-cp', path.join(bt, 'lib', jarFile), main, ...args]);
const list = (dir, ext) => fs.readdirSync(dir, { recursive: true }).filter((f) => f.endsWith(ext)).map((f) => path.join(dir, f));

const ks = path.join(keyDir, 'tela.jks');
const pass = path.join(keyDir, 'senha.txt');
if (!fs.existsSync(ks) || !fs.existsSync(pass)) throw new Error(`chave de assinatura não encontrada em ${keyDir}`);

const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'tela-apk-'));
const dist = path.join(here, '..', 'dist');
fs.mkdirSync(dist, { recursive: true });
try {
  const t = (f) => path.join(tmp, f);
  const aapt = path.join(bt, 'aapt2.exe');
  run(aapt, ['compile', '--dir', path.join(here, 'res'), '-o', t('res.zip')]);
  run(aapt, ['link', '-o', t('base.apk'), '-I', jar, '--manifest', path.join(here, 'AndroidManifest.xml'),
    '-A', path.join(here, 'assets'), '--java', t('gen'), '--min-sdk-version', '26', '--target-sdk-version', '35',
    '--version-code', String(code), '--version-name', version, t('res.zip')]);
  run(path.join(jdk, 'javac.exe'), ['-nowarn', '-Xlint:-options', '-encoding', 'UTF-8', '-source', '8', '-target', '8', '-bootclasspath', [jar, path.join(bt, 'core-lambda-stubs.jar')].join(path.delimiter),
    '-d', t('classes'), ...list(path.join(here, 'java'), '.java'), ...list(t('gen'), '.java')]);
  fs.mkdirSync(t('dex'));
  java('d8.jar', 'com.android.tools.r8.D8', ['--release', '--min-api', '26', '--lib', jar, '--output', t('dex'), ...list(t('classes'), '.class')]);
  run(path.join(jdk, 'jar.exe'), ['uf', t('base.apk'), '-C', t('dex'), 'classes.dex']);
  run(path.join(bt, 'zipalign.exe'), ['-f', '-P', '16', '4', t('base.apk'), t('alinhado.apk')]);
  const out = path.join(dist, 'Tela.apk');
  java('apksigner.jar', 'com.android.apksigner.ApkSignerTool', ['sign', '--ks', ks, '--ks-pass', `file:${pass}`, '--v4-signing-enabled', 'false', '--out', out, t('alinhado.apk')]);
  java('apksigner.jar', 'com.android.apksigner.ApkSignerTool', ['verify', '--print-certs', out]);
  console.log(`pronto: ${out} (Tela ${version}, código ${code}, ${(fs.statSync(out).size / 1024).toFixed(0)} KB)`);
} finally {
  fs.rmSync(tmp, { recursive: true, force: true });
}
