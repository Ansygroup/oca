@echo off
setlocal EnableDelayedExpansion

rem NOCA Controllers Setup Script
rem This script installs all requirements for browser_controller, computer_controller, and terminal_controller services

echo ======================================
echo NOCA Controllers Setup Script
echo ======================================
echo.

rem Get script directory
set "SCRIPT_DIR=%~dp0"
cd /d "%SCRIPT_DIR%"

echo Working directory: %SCRIPT_DIR%

rem Verify service directories exist
set "MISSING_DIRS="
if not exist "browser_controller" set "MISSING_DIRS=1"
if not exist "computer_controller" set "MISSING_DIRS=1"
if not exist "terminal_controller" set "MISSING_DIRS=1"

if defined MISSING_DIRS (
    echo ERROR: Service directories not found!
    echo Make sure you're running this from the noca-services directory
    exit /b 1
)

rem Check for Python
echo Checking for Python...
set "PYTHON_CMD="

rem Try python first
where python >nul 2>nul
if %errorlevel% equ 0 (
    python --version >temp_version.txt 2>&1
    if exist temp_version.txt (
        set /p VERSION=<temp_version.txt
        del temp_version.txt
        echo !VERSION! | findstr /C:"Python 3" >nul
        if !errorlevel! equ 0 (
            echo !VERSION! | findstr /C:"Microsoft Store" >nul
            if !errorlevel! neq 0 (
                set "PYTHON_CMD=python"
                echo √ Found: !VERSION!
            )
        )
    )
)

rem Try python3 if python didn't work
if not defined PYTHON_CMD (
    where python3 >nul 2>nul
    if !errorlevel! equ 0 (
        python3 --version >temp_version.txt 2>&1
        if exist temp_version.txt (
            set /p VERSION=<temp_version.txt
            del temp_version.txt
            echo !VERSION! | findstr /C:"Python 3" >nul
            if !errorlevel! equ 0 (
                echo !VERSION! | findstr /C:"Microsoft Store" >nul
                if !errorlevel! neq 0 (
                    set "PYTHON_CMD=python3"
                    echo √ Found: !VERSION!
                )
            )
        )
    )
)

rem If no Python found, try to install with winget
if not defined PYTHON_CMD (
    echo.
    echo × Python 3 not found or only Microsoft Store stub detected
    echo.
    
    rem Try winget installation
    where winget >nul 2>nul
    if !errorlevel! equ 0 (
        echo Installing Python with winget...
        echo.
        
        echo Running: winget install Python.Python.3.11
        winget install Python.Python.3.11
        if !errorlevel! equ 0 (
            echo.
            echo √ Python installation completed!
            echo IMPORTANT: Please restart your terminal now and run this script again
            echo ^(This is needed for PATH changes to take effect^)
            exit /b 0
        ) else (
            echo.
            echo × Winget installation failed
        )
    ) else (
        echo × Winget not found
    )
    
    echo.
    echo Please install Python manually:
    echo 1. Go to: https://www.python.org/downloads/
    echo 2. Download Python 3.11+ for Windows
    echo 3. Run installer and CHECK 'Add Python to PATH'
    echo 4. Restart your terminal
    echo 5. Run this script again
    echo.
    echo Or try manually: winget install Python.Python.3.11
    exit /b 1
)

rem Create virtual environment
echo.
echo Setting up virtual environment...
echo --------------------------------

if exist "venv" (
    echo Virtual environment already exists, removing old one...
    rmdir /s /q venv
)

echo Creating new virtual environment...
%PYTHON_CMD% -m venv venv

rem Check if venv was created successfully
if not exist "venv\Scripts\activate.bat" (
    echo × Failed to create virtual environment
    exit /b 1
)

echo √ Virtual environment created

rem Configure temp directories for Windows
echo.
echo Configuring temp directories...
echo -------------------------------

rem Create C:\tmp if it doesn't exist
if not exist "C:\tmp" (
    echo Creating C:\tmp directory...
    mkdir "C:\tmp" 2>nul
    if !errorlevel! neq 0 (
        echo Warning: Could not create C:\tmp directory
    )
)

rem Set temp directory variables to use C: drive
set "TMPDIR=C:\tmp"
set "TEMP=C:\tmp"
set "TMP=C:\tmp"
echo √ Temp directories set to C:\tmp

rem Install requirements
echo.
echo Installing Python packages...
echo -----------------------------

rem Use virtual environment Python
venv\Scripts\python.exe -m pip install --upgrade pip
if !errorlevel! neq 0 (
    echo × Failed to upgrade pip
    exit /b 1
)

venv\Scripts\python.exe -m pip install -r requirements.txt
if !errorlevel! neq 0 (
    echo × Failed to install requirements
    exit /b 1
)

echo √ All packages installed successfully

if defined SKIP_PLAYWRIGHT_BROWSER_INSTALL (
    echo.
    echo Skipping Playwright browser install; packaged services provision host Chromium at runtime.
    goto setup_complete
)

rem Configure Playwright browsers path
echo.
echo Configuring Playwright browsers path...
echo --------------------------------------

rem Create C:\pw-browsers directory if it doesn't exist
if not exist "C:\pw-browsers" (
    echo Creating C:\pw-browsers directory...
    mkdir "C:\pw-browsers" 2>nul
    if !errorlevel! neq 0 (
        echo Warning: Could not create C:\pw-browsers directory
    )
)

rem Set Playwright browsers path for current session
set "PLAYWRIGHT_BROWSERS_PATH=C:\pw-browsers"
echo √ Playwright browsers path set to C:\pw-browsers

rem Set Playwright browsers path permanently in system environment
echo Setting Playwright browsers path permanently...
setx PLAYWRIGHT_BROWSERS_PATH "C:\pw-browsers" /M >nul 2>&1
if !errorlevel! equ 0 (
    echo √ Playwright browsers path set permanently in system environment
) else (
    echo Warning: Could not set system environment variable permanently
    echo You may need to run as Administrator for permanent system-wide settings
)

rem Install Playwright browsers
echo.
echo Installing Playwright browsers...
echo --------------------------------

echo Using PLAYWRIGHT_BROWSERS_PATH: %PLAYWRIGHT_BROWSERS_PATH%
venv\Scripts\python.exe -m playwright install chromium --with-deps --no-shell
if !errorlevel! equ 0 (
    echo √ Playwright browsers installed successfully to %PLAYWRIGHT_BROWSERS_PATH%
) else (
    echo Warning: Playwright browser installation failed, but continuing...
    echo You may need to run 'playwright install chromium --with-deps --no-shell' manually later
    echo Make sure PLAYWRIGHT_BROWSERS_PATH is set to: C:\pw-browsers
)

:setup_complete
echo.
echo ======================================
echo √ Setup Complete!
echo ======================================
echo.
echo To start all services:
echo   run_executables.bat  rem recommended for built executables
echo   start.bat            rem legacy source-mode helper
echo.
echo To start individual services:
echo   cd browser_controller ^&^& ..\venv\Scripts\python launcher.py   rem Port 8001
echo   venv\Scripts\python -m computer_controller.run_server  rem Port 8000
echo   cd terminal_controller ^&^& ..\venv\Scripts\python run_server.py  rem Port 8002
echo.
echo Remember to activate the virtual environment first:
echo   venv\Scripts\activate
echo.
echo To build standalone executables:
echo   scripts\build_executables.bat
echo   ^(Browser binaries are host-provisioned by run_executables.bat^)
echo.

endlocal
