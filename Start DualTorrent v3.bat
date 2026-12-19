@echo off
title DualTorrent v3
cd /d "%~dp0"
if exist "%~dp0venv\Scripts\pythonw.exe" (
    start "" "%~dp0venv\Scripts\pythonw.exe" "%~dp0dualtorrent_v3.py"
) else (
    start "" pythonw "%~dp0dualtorrent_v3.py"
)
