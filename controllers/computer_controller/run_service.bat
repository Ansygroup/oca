@echo off
setlocal

set "SERVICE_ROOT=%~dp0"
set "REPO_ROOT=%SERVICE_ROOT%.."

if exist "%REPO_ROOT%\dist\computer_controller.exe" (
    "%REPO_ROOT%\dist\computer_controller.exe"
    exit /b %errorlevel%
)

cd /d "%REPO_ROOT%"
python -m computer_controller.run_server
exit /b %errorlevel%
