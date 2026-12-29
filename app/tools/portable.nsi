; Tela.exe portátil.
; Na primeira vez (ou quando a versão muda) descompacta o app em
; %LOCALAPPDATA%\Tela\app-<versão> mostrando a imagem de abertura; nas próximas
; vezes só abre, instantâneo. Não instala nada e não pede administrador.
;
; Definições vindas do build-portable.js:
;   OUT_FILE, APP_DIR, ICON, SPLASH, VERSION, BUILD_ID
; BASE_DIR só muda em teste.

Unicode true
!ifndef COMPRESSOR
  !define COMPRESSOR "/SOLID lzma"
!endif
SetCompressor ${COMPRESSOR}
!ifndef BASE_DIR
  !define BASE_DIR "$LOCALAPPDATA\Tela"
!endif
RequestExecutionLevel user
CRCCheck off
WindowIcon off
AutoCloseWindow true
ShowInstDetails nevershow

!include "LogicLib.nsh"
!include "FileFunc.nsh"

Name "Tela"
Caption "Tela"
OutFile "${OUT_FILE}"
Icon "${ICON}"
VIProductVersion "${VERSION}.0"
VIAddVersionKey "ProductName" "Tela"
VIAddVersionKey "FileDescription" "Tela - compartilhamento de tela"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "LegalCopyright" "Uso entre amigos"

Var Ready
Var Base

Function .onInit
  StrCpy $Base "${BASE_DIR}"
  ; Um Tela.exe por vez: quem clica duas vezes (a abertura demora alguns
  ; segundos) espera o primeiro terminar, em vez de os dois mexerem nas pastas.
  ; O Windows solta o mutex sozinho quando este processo termina.
  System::Call 'kernel32::CreateMutexW(p 0, i 1, w "TelaPreparando") p .r0 ?e'
  Pop $1
  ${If} $1 = 183 ; ERROR_ALREADY_EXISTS
    System::Call 'kernel32::WaitForSingleObject(p r0, i 180000)'
  ${EndIf}
  StrCpy $INSTDIR "$Base\app-${BUILD_ID}"
  StrCpy $Ready 0
  ; Já descompactado e inteiro? Então só abre.
  ${If} ${FileExists} "$INSTDIR\.pronto"
  ${AndIf} ${FileExists} "$INSTDIR\Tela.exe"
  ${AndIf} ${FileExists} "$INSTDIR\resources\bin\ffmpeg.exe"
  ${AndIf} ${FileExists} "$INSTDIR\resources\bin\tela-helper.exe"
    StrCpy $Ready 1
    SetSilent silent
  ${EndIf}
FunctionEnd

Function .onGUIInit
  ${If} $Ready != 1
    InitPluginsDir
    File /oname=$PLUGINSDIR\splash.bmp "${SPLASH}"
    BgImage::SetBg $PLUGINSDIR\splash.bmp
    BgImage::Redraw
  ${EndIf}
FunctionEnd

Section
  ${If} $Ready != 1
    HideWindow
    SetOutPath "$INSTDIR"
    ; Se faltava só um pedaço e o Tela está aberto, repõe o que falta e pula o
    ; que está em uso.
    SetOverwrite try
    File /r "${APP_DIR}\*.*"
    FileOpen $0 "$INSTDIR\.pronto" w
    FileWrite $0 "${BUILD_ID}"
    FileClose $0
    ; Apaga as outras versões, menos a que estiver aberta: RMDir apagaria tudo
    ; que não está em uso naquele instante (como o ffmpeg) e ela pararia de
    ; transmitir. O Windows não deixa abrir para escrita um .exe rodando.
    FindFirst $1 $2 "$Base\app-*"
    ${DoWhile} $2 != ""
      ${If} "$Base\$2" != "$INSTDIR"
        StrCpy $4 0
        ${If} ${FileExists} "$Base\$2\Tela.exe"
          ClearErrors
          FileOpen $3 "$Base\$2\Tela.exe" a
          ${If} ${Errors}
            StrCpy $4 1
          ${Else}
            FileClose $3
          ${EndIf}
        ${EndIf}
        ${If} $4 = 0
          RMDir /r "$Base\$2"
        ${EndIf}
      ${EndIf}
      FindNext $1 $2
    ${Loop}
    FindClose $1
    BgImage::Destroy
  ${EndIf}
  ${GetParameters} $R0
  ; --tela-launcher: onde está este Tela.exe, para a atualização automática
  ; trocar o arquivo que a pessoa realmente abre.
  Exec '"$INSTDIR\Tela.exe" "--tela-launcher=$EXEPATH" $R0'
SectionEnd
