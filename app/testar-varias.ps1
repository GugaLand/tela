# Simula duas pessoas transmitindo ao mesmo tempo (só para testes no próprio PC)
# e abre a janela de espectador de teste. Ao fechar a janela, as transmissões param.
#   "Teste 1": tela inteira, sem som
#   "Teste 2": tela inteira, com o som do PC (menos Discord e a própria janela de teste)
$ErrorActionPreference = 'Stop'
$helper = Join-Path $PSScriptRoot '..\helper\bin\tela-helper.exe'
$electron = Join-Path $PSScriptRoot 'node_modules\electron\dist\electron.exe'

$t1 = Start-Process -FilePath $helper -PassThru -WindowStyle Hidden -ArgumentList @(
  'serve', '-name', '"Teste 1"', '-title', '"Tela inteira (sem som)"', '-port', '47820', '-res', '1080', '-fps', '60', '-audio', 'none')
$t2 = Start-Process -FilePath $helper -PassThru -WindowStyle Hidden -ArgumentList @(
  'serve', '-name', '"Teste 2"', '-title', '"Tela inteira (com som)"', '-port', '47830', '-res', '1080', '-fps', '60',
  '-audio', 'screen', '-audio-exclude', 'discord.exe,discordptb.exe,discordcanary.exe,electron.exe')
try {
  $env:TELA_SHOW_SELF = '1'
  Start-Process -FilePath $electron -ArgumentList "`"$PSScriptRoot`"" -Wait
} finally {
  Stop-Process -Id $t1.Id, $t2.Id -Force -ErrorAction SilentlyContinue
}
