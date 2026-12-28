@echo off
setlocal
cd /d "%~dp0"
start "LitePlay Move Host" /min "%~dp0liteplay-move.exe" serve
timeout /t 1 /nobreak >nul
start "LitePlay Move" "%~dp0LitePlayMove.exe"
