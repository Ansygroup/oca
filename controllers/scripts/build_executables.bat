@echo off
setlocal EnableDelayedExpansion

rem Build script for compiling NOCA Controllers to executables
echo ======================================
echo NOCA Controllers Executable Builder
echo ======================================
echo.

rem Get script directory
set "SCRIPT_DIR=%~dp0"
cd /d "%SCRIPT_DIR%"
cd ..

echo Working directory: %CD%
echo.

rem Check if virtual environment exists
if not exist "venv" (
    echo ERROR: Virtual environment not found!
    echo Please run setup.bat first.
    exit /b 1
)

rem Activate virtual environment (Windows)
echo Activating virtual environment...
call venv\Scripts\activate.bat
if %errorlevel% neq 0 (
    echo ERROR: Failed to activate virtual environment
    exit /b 1
)

rem Install PyInstaller if not already installed
echo Installing PyInstaller...
python -m pip install -r computer_controller/requirements-build.txt
if %errorlevel% neq 0 (
    echo ERROR: Failed to install PyInstaller
    exit /b 1
)

echo.
echo Browser binaries are not bundled; target launchers provision host Chromium at runtime.

python scripts\verify_build_security.py --output build\security-inventory.json
if %errorlevel% neq 0 exit /b 1

rem Create dist directory if it doesn't exist
if not exist "dist" mkdir dist

echo.
echo Building executables...
echo ----------------------

rem Build Browser Service
echo Building Browser Service...
pyinstaller scripts/browser_controller.spec --clean --noconfirm
if %errorlevel% neq 0 (
    echo ERROR: Failed to build Browser Controller
    exit /b 1
)
echo √ Browser Controller built successfully

rem Build Computer Controller
echo Building Computer Controller...
python -m PyInstaller computer_controller/packaging/computer_controller.spec --clean --noconfirm
if %errorlevel% neq 0 (
    echo ERROR: Failed to build Computer Controller
    exit /b 1
)
echo √ Computer Controller built successfully

rem Build Terminal Controller
echo Building Terminal Controller...
pyinstaller scripts/terminal_controller.spec --clean --noconfirm
if %errorlevel% neq 0 (
    echo ERROR: Failed to build Terminal Controller
    exit /b 1
)
echo √ Terminal Controller built successfully

python scripts\verify_build_security.py --artifacts dist --output build\security-inventory.json
if %errorlevel% neq 0 exit /b 1

echo.
echo ======================================
echo Build Complete!
echo ======================================
echo.
echo Executables created in dist/ directory:
echo   - browser_controller.exe (browser binary host-provisioned at runtime)
echo   - computer_controller.exe
echo   - terminal_controller.exe
echo.
echo You can now run these executables directly or use run_executables.bat
echo.
echo Target launchers will detect/install Chromium and set browser environment variables.
echo.

rem Deactivate virtual environment
deactivate

endlocal
