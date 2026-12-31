'use strict';
const { contextBridge, ipcRenderer } = require('electron');

const on = (channel) => (cb) => {
  const fn = (_e, payload) => cb(payload);
  ipcRenderer.on(channel, fn);
  return () => ipcRenderer.removeListener(channel, fn);
};

contextBridge.exposeInMainWorld('tela', {
  getConfig: () => ipcRenderer.invoke('config:get'),
  getEncoder: () => ipcRenderer.invoke('encoder:get'),
  setConfig: (patch) => ipcRenderer.invoke('config:set', patch),
  listSources: () => ipcRenderer.invoke('sources:list'),
  listAudioApps: () => ipcRenderer.invoke('audio:apps'),
  firewallCheck: () => ipcRenderer.invoke('firewall:check'),
  firewallSetup: () => ipcRenderer.invoke('firewall:setup'),
  startBroadcast: (opts) => ipcRenderer.invoke('broadcast:start', opts),
  stopBroadcast: () => ipcRenderer.invoke('broadcast:stop'),
  setPointing: (on) => ipcRenderer.invoke('broadcast:pointing', on),
  setLiveQuality: (q) => ipcRenderer.invoke('broadcast:quality', q),
  hotkeyStatus: () => ipcRenderer.invoke('hotkeys:status'),
  pauseHotkeys: (paused) => ipcRenderer.invoke('hotkeys:pause', paused),
  onHotkeys: on('hotkeys'),
  getBroadcast: () => ipcRenderer.invoke('broadcast:get'),
  setFullscreen: (on) => ipcRenderer.invoke('window:fullscreen', on),
  showWindow: () => ipcRenderer.invoke('window:show'),
  pipAspect: (r) => ipcRenderer.send('pip:aspect', r),
  onPipClosed: on('pip-closed'),
  onWatchRequest: on('watch-request'),
  openLogs: () => ipcRenderer.invoke('logs:open'),
  copyReport: () => ipcRenderer.invoke('logs:report'),
  diagState: (st) => ipcRenderer.send('diag:state', st),
  relaunch: () => ipcRenderer.invoke('app:relaunch'),
  getUpdate: () => ipcRenderer.invoke('update:get'),
  checkUpdate: () => ipcRenderer.invoke('update:check'),
  getVersion: () => ipcRenderer.invoke('app:version'),
  installUpdate: () => ipcRenderer.invoke('update:install'),
  onUpdate: on('update'),
  onUpdateProgress: on('update-progress'),
  log: (msg) => ipcRenderer.send('log', String(msg).slice(0, 800)),
  onLive: on('live'),
  getPhone: () => ipcRenderer.invoke('phone:get'),
  setPhone: (on) => ipcRenderer.invoke('phone:set', on),
  forgetPhones: () => ipcRenderer.invoke('phone:forget'),
  onPhone: on('phone'),
  onNetwork: on('network'),
  onBroadcast: on('broadcast'),
  onFullscreen: on('fullscreen'),
});
