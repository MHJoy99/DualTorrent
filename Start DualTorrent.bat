@echo off
title DualTorrent
cd /d "%~dp0"
if not exist dualtorrent.exe (
    echo dualtorrent.exe not found. Building first...
    call "Build DualTorrent.bat"
)
start "" "%~dp0dualtorrent.exe"
