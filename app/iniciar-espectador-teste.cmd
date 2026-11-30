@echo off
rem Abre uma SEGUNDA janela do Tela que consegue assistir a transmissao do proprio PC (so para testes).
set TELA_SHOW_SELF=1
start "" "%~dp0node_moduleslectron\distlectron.exe" "%~dp0."
