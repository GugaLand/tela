# Tela

Compartilhamento de tela para Windows via rede ZeroTier (substituto do Go Live do Discord).

## Ambiente de desenvolvimento (Fase 0)
- Node.js 26 LTS, Go 1.27, Git, Python 3, VS 2022 Build Tools (C++)
- ffmpeg 9.1 (build GPL de FFmpeg-Builds) em `helper/bin/ffmpeg.exe` (não versionado)

## Estrutura
- `helper/` — helper nativo em Go (captura, encode por hardware via ffmpeg, WebRTC via Pion)
- `app/` — interface Electron
