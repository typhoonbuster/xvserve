@echo off
rem Start the xvserver private server (configuration: xvserver.json, created on first start).
cd /d "%~dp0"
xvserver.exe serve -config xvserver.json
pause
