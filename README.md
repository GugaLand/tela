# Tela

Compartilhamento de tela para Windows entre amigos, no lugar do Go Live do Discord
(a voz continua no Discord). Tudo passa pela rede **ZeroTier** de vocês: sem
servidores na internet, sem mexer no modem.

- Um único `Tela.exe` para todo mundo: serve para transmitir e para assistir.
- Transmite a tela inteira ou só um aplicativo, com o som dele (ou de todos os apps, menos os excluídos; o Discord fica sempre de fora).
- Codifica uma vez na placa de vídeo (NVIDIA, AMD ou Intel; sem placa, usa um modo leve) e manda o mesmo vídeo para todos.
- Resolução 720p / 1080p / 1440p / 4K / Fonte e 15 / 30 / 60 quadros por segundo; a qualidade se ajusta sozinha se a internet ou o PC não aguentarem.
- Quem está com a internet ruim recebe uma versão mais leve do vídeo, sem mudar nada para os outros.
- Quem assiste pode apontar um lugar na tela de quem transmite, se ele deixar (pelo PC ou pelo celular).
- Dá para assistir várias pessoas ao mesmo tempo e escolher de quem ouvir o som.

## Para quem vai usar

1. Tenha o **ZeroTier** aberto e conectado à rede do grupo.
2. Abra o **Tela.exe**. Na primeira vez ele leva alguns segundos para preparar os arquivos; depois abre na hora.
   - Depois disso dá para achar pela pesquisa do Windows: tecla **Windows** e digite **Tela** (ele cria um atalho no Menu Iniciar; se você apagar, ele não volta).
   - Se o Windows mostrar "O Windows protegeu o computador", clique em **Mais informações** → **Executar assim mesmo** (o programa não tem assinatura digital paga).
3. **Assistir:** clique em quem está em "Ao vivo agora".
4. **Transmitir:** clique em **Transmitir**, escolha a tela ou o aplicativo, a resolução e os quadros por segundo, e clique em **Ao vivo**.
   - Na primeira transmissão o Windows pede permissão para os amigos conseguirem se conectar. Clique em **Sim**. Isso cria uma regra só no firewall do próprio PC; **o modem não precisa de nenhuma configuração**.
5. **Ver no celular (Android):** em **Configurações**, marque **Ver no celular**, baixe o app pelo QR code e digite nele o código que aparece. O celular precisa estar no Wi-Fi da mesma casa, e o PC ligado com o Tela aberto.
6. Não aparece ninguém? Na engrenagem (**Configurações**) dá para digitar o endereço ZeroTier do amigo.

O programa fica guardado em `%LOCALAPPDATA%\Tela` e as configurações em `%APPDATA%\Tela`.
Os registros (para pedir ajuda) ficam em `%APPDATA%\Tela\logs`.

## Como funciona

```
 Quem transmite                                              Quem assiste
┌─────────────────────────────────────────────┐            ┌────────────────────┐
│ Tela.exe (Electron: interface)              │            │ Tela.exe           │
│   └─ tela-helper.exe (Go)                   │  WebRTC    │  RTCPeerConnection │
│        ├─ ffmpeg: captura WGC + encode GPU ─┼──vídeo────▶│  (decodifica na    │
│        ├─ WASAPI por processo → ffmpeg Opus─┼──áudio────▶│   placa de vídeo)  │
│        ├─ Pion WebRTC (1 encode, N envios)  │            └────────────────────┘
│        ├─ WebSocket de sinalização (TCP 47800)          (outros espectadores...)
│        └─ responde à descoberta (UDP 47801)  ◀── "quem está ao vivo?" (broadcast)
└─────────────────────────────────────────────┘
```

- **helper/** — Go. Captura com Windows Graphics Capture (`gfxcapture` do ffmpeg), escala e converte cor na GPU, codifica com NVENC/AMF/QSV (testados nessa ordem, com fallback para x264). Cada quadro é empacotado uma vez, e os mesmos pacotes vão para todos os espectadores daquela versão do vídeo. ICE só nos IPs do ZeroTier, uma porta UDP fixa, sem STUN/TURN/mDNS. O áudio usa WASAPI *process loopback* (COM chamado direto do Go, sem cgo).
- **app/** — Electron. Tela inicial, descoberta, seleção de captura com miniaturas, espectador (grade com várias transmissões).
- **Duas versões do vídeo** (`helper/lanes.go`) — a normal e uma leve (até 40% dos dados), num segundo encoder que só roda quando alguém precisa e só com encoder na placa de vídeo. Se a minoria está com a conexão ruim, ela passa para a leve; se é a maioria, o limite é a internet de quem transmite e a normal baixa pela escada. A troca acontece num keyframe, com a numeração dos pacotes reescrita para cada espectador, então a imagem não para.
- **Imagem mais nítida** (`helper/boost.go`) — com encoder na placa de vídeo, e depois de 10 s com todos recebendo bem, o bitrate sobe até 80% na mesma resolução. Volta ao normal se alguém piorar ou se entrar mais gente (e mede de novo), e não liga com celular assistindo nem com alguém na versão leve. Se a mesma soma de envio falhar duas vezes, o app não a tenta de novo por um dia.
- **Apontar** (`helper/point.go`) — o clique vai pelo WebSocket; o helper converte para a posição na tela e o app mostra uma janelinha que não recebe clique nem foco e não entra na captura.
- **android/** — app para assistir pelo celular. É uma página (WebView) com um pouco de Java para achar o PC, girar a tela e se atualizar. O celular não entra no ZeroTier: com "Ver no celular" ligado, o helper (`phone.go`) recebe a transmissão do amigo e repassa os mesmos pacotes pela rede de casa, sem converter nada. O celular é ligado ao PC por um código de 6 números.
- **Ajuste automático** — a saúde de cada espectador vem dos relatórios RTCP (perda e ping); o atraso do encoder indica PC sobrecarregado. Uma "escada" desce bitrate → FPS → resolução e volta aos poucos. Troca de qualidade sem piscar (o ffmpeg novo assume no primeiro keyframe).

## Desenvolvimento

Requisitos: Node.js 22+, Go 1.24+, e o `ffmpeg.exe` 8.0+ (build GPL com `gfxcapture`, AMF/NVENC/QSV, libx264 e libopus — por exemplo o de [FFmpeg-Builds](https://github.com/FFmpeg-Builds/FFmpeg-Builds/releases)) em `helper/bin/ffmpeg.exe`.

```bat
cd helper
go build -o bin/tela-helper.exe .

cd ..\app
npm install
node node_modules/electron/install.js   & rem se o npm bloquear o download do Electron
iniciar.cmd                             & rem abre o app em modo de desenvolvimento
```

Atalhos de teste em `app/`:
- `iniciar-espectador-teste.cmd` — segunda janela que consegue assistir a transmissão do próprio PC.
- `testar-varias-transmissoes.cmd` — simula duas pessoas ao vivo.
- `helper/cmd/testviewer` — espectador sintético (`-n` espectadores, `-freeze` para simular um travado).

### Gerar o Tela.apk

`node android/build.js` gera `dist/Tela.apk` com a mesma versão do `app/package.json`. Precisa de um JDK 21 e do Android SDK (`build-tools` e `platforms`) em `%USERPROFILE%\android-build`, e da chave de assinatura em `%USERPROFILE%\.tela-chave` (fora do repositório). O arquivo vai na mesma release do `Tela.exe`: é de lá que o celular se atualiza, e ele só aceita um APK assinado com a mesma chave.

### Gerar o Tela.exe

```bat
cd app
npm run dist
```

Saída: `dist/Tela.exe`. O electron-builder monta o app (`dist/win-unpacked`) e o
`tools/build-portable.js` embrulha num exe portátil com NSIS que descompacta só na
primeira vez (o alvo `portable` do electron-builder descompactava ~400 MB a cada
abertura). Ícone e imagem de abertura: `npm run assets`.
