@echo off
title DualTorrent - Build
cd /d "%~dp0"
echo Building DualTorrent (Windows GUI binary)...
go build -ldflags "-H=windowsgui -s -w" -o dualtorrent.exe .
if %errorlevel% neq 0 (
    echo Build failed. Make sure Go 1.24+ is installed.
    pause
    exit /b 1
)
echo Done! Launch DualTorrent via "Start DualTorrent.bat" or dualtorrent.exe.
pause
