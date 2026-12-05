@echo off
rem Start the xvserve private server (configuration: xvserver.json, created on first start).
cd /d "%~dp0"
xvserve.exe serve -config xvserver.json
pause
