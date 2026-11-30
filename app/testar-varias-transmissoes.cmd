@echo off
rem Simula duas pessoas transmitindo do proprio PC e abre a janela de espectador de teste.
rem Ao fechar a janela, as transmissoes de teste param sozinhas.
start "" /min powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0testar-varias.ps1"
