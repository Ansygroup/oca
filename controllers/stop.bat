@echo off
setlocal EnableDelayedExpansion

rem Force Stop Script - Requires Admin Privileges
rem This script aggressively kills all Python processes on the specified ports

echo ======================================
echo NOCA Controllers Force Stop Script
echo ======================================
echo.
echo This script will forcefully terminate:
echo   - Computer Interaction service on port 8000
echo   - Browser Use service on port 8001
echo   - Terminal Use service on port 8002
echo.

rem Check for admin privileges
net session >nul 2>&1
if %errorlevel% neq 0 (
    echo ERROR: This script requires administrator privileges.
    echo Right-click and select "Run as administrator"
    pause
    exit
)

rem Get the directory where the script is located
set "SCRIPT_DIR=%~dp0"
cd /d "%SCRIPT_DIR%"

echo Forcefully stopping all NOCA services on ports 8000, 8001, 8002...
echo.

rem Now specifically target our ports
set "PORTS=8000 8001 8002"
for %%p in (%PORTS%) do (
    echo.
    echo Checking port %%p...
    
    rem Find and kill any process on this port
    for /f "tokens=5" %%i in ('netstat -aon ^| findstr ":%%p " ^| findstr "LISTENING"') do (
        if %%i GTR 0 (
            echo   Killing process %%i on port %%p
            taskkill /f /pid %%i /t >nul 2>&1
            
            rem Use WMIC to terminate as well
            wmic process where ProcessId=%%i delete >nul 2>&1
            
            rem PowerShell force kill
            powershell -Command "Stop-Process -Id %%i -Force -ErrorAction SilentlyContinue" >nul 2>&1
        )
    )
)

rem Clean up all PID files
if exist "logs\*.pid" del "logs\*.pid" >nul 2>&1

rem Final check
echo.
echo Final port status:
echo ------------------------
for %%p in (%PORTS%) do (
    netstat -an | findstr ":%%p " | findstr "LISTENING" >nul 2>&1
    if !errorlevel! equ 0 (
        echo × Port %%p is STILL IN USE
        netstat -aon | findstr ":%%p " | findstr "LISTENING"
    ) else (
        echo √ Port %%p is free
    )
)

echo.
echo ======================================
echo All NOCA services force stop completed
echo ======================================
echo.
echo If ports 8000, 8001, or 8002 are still in use, you may need to:
echo 1. Restart your computer
echo 2. Check for antivirus/firewall blocking the termination
echo 3. Use Task Manager to manually end the Python processes
echo.
pause
exit
