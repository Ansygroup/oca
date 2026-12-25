@echo off
setlocal

set "SCRIPT_DIR=%~dp0"
cd /d "%SCRIPT_DIR%\..\.."

python -m PyInstaller computer_controller\packaging\computer_controller.spec --clean --noconfirm
if %errorlevel% neq 0 exit /b %errorlevel%

echo Built dist\computer_controller.exe
endlocal
