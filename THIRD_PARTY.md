# Componentes de terceiros

O `Tela.exe` inclui programas e bibliotecas de outros projetos, cada um com a sua licença.

## FFmpeg (GPL versão 3)

O `Tela.exe` traz o `ffmpeg.exe` sem modificações, usado como programa separado para
capturar a tela e codificar vídeo e áudio.

- Versão: `n9.1-34-g0cad0744d7-20261212`, build `ffmpeg-n9.1-latest-win64-gpl-9.1` do projeto
  FFmpeg-Builds: https://github.com/FFmpeg-Builds/FFmpeg-Builds/releases
- Código-fonte do FFmpeg: https://git.ffmpeg.org/ffmpeg.git (tag `n9.1` + commit `0cad0744d7`)
- Scripts de compilação da build (com as versões de todas as bibliotecas incluídas, como x264,
  libopus e AMF): https://github.com/FFmpeg-Builds/FFmpeg-Builds
- Texto da licença: GNU General Public License v3 — https://www.gnu.org/licenses/gpl-3.0.html
  (também anexado à release como `LICENSE-ffmpeg.txt`)

## Electron e Chromium (MIT e licenças do Chromium)

A interface usa o Electron. Os textos das licenças vão junto do programa, na pasta em que o
Tela é descompactado (`%LOCALAPPDATA%\Tela\app-*`): `LICENSE.electron.txt` e
`LICENSES.chromium.html`.

## Bibliotecas Go do helper

- Pion WebRTC, ICE, RTP, RTCP, interceptor — MIT — https://github.com/pion
- gorilla/websocket — BSD-2-Clause — https://github.com/gorilla/websocket
- golang.org/x/sys, golang.org/x/net, golang.org/x/crypto — BSD-3-Clause — https://go.googlesource.com
