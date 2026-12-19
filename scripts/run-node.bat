@echo off
REM ============================================================
REM  check-host node - single click launcher for Windows
REM  1. Downloads the client exe from GitHub Releases if missing
REM  2. Runs it and keeps it connected to the server
REM  Edit SERVER_URL below if you self-host the server.
REM ============================================================
setlocal

REM Default server; overridable via environment or command line
if "%SERVER_URL%"=="" set SERVER_URL=ws://127.0.0.1:8437/ws/node
if not "%~1"=="" set SERVER_URL=%~1

set NODE_EXE=%~dp0check-host-node.exe
set REPO=Sep121/check-host

if exist "%NODE_EXE%" goto run

echo check-host-node.exe not found next to this script.
echo Downloading the latest release from github.com/%REPO% ...
powershell -NoProfile -ExecutionPolicy Bypass -Command ^
  "$ProgressPreference='SilentlyContinue';" ^
  "$rel = Invoke-RestMethod -Uri ('https://api.github.com/repos/%REPO%/releases/latest');" ^
  "$asset = $rel.assets ^| Where-Object { $_.name -like 'check-host-node-windows-amd64.exe' } ^| Select-Object -First 1;" ^
  "Invoke-WebRequest -Uri $asset.browser_download_url -OutFile '%NODE_EXE%';" ^
  "Write-Host ('Downloaded ' + $asset.name)"
if errorlevel 1 (
  echo Download failed. Grab check-host-node-windows-amd64.exe manually from:
  echo   https://github.com/%REPO%/releases
  echo and place it next to this script, then run it again.
  pause
  goto :eof
)

:run
echo Starting check-host node client (server: %SERVER_URL%) ...
"%NODE_EXE%" -server "%SERVER_URL%"
echo.
echo Client stopped.
pause
