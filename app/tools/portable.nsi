; Tela.exe portátil.
; Na primeira vez (ou quando a versão muda) descompacta o app em
; %LOCALAPPDATA%\Tela\app-<versão> mostrando a imagem de abertura; nas próximas
; vezes só abre, instantâneo. Não instala nada e não pede administrador.
;
; Definições vindas do build-portable.js:
;   OUT_FILE, APP_DIR, ICON, SPLASH, VERSION, BUILD_ID

Unicode true
!ifndef COMPRESSOR
  !define COMPRESSOR "/SOLID lzma"
!endif
SetCompressor ${COMPRESSOR}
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
  StrCpy $Base "$LOCALAPPDATA\Tela"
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
    File /r "${APP_DIR}\*.*"
    FileOpen $0 "$INSTDIR\.pronto" w
    FileWrite $0 "${BUILD_ID}"
    FileClose $0
    ; Apaga versões antigas (se alguma estiver aberta, fica para a próxima).
    FindFirst $1 $2 "$Base\app-*"
    ${DoWhile} $2 != ""
      ${If} "$Base\$2" != "$INSTDIR"
        RMDir /r "$Base\$2"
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
