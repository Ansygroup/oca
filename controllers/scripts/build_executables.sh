#!/bin/bash

# Build script for compiling NOCA Controllers to executables
set -e

echo "======================================"
echo "NOCA Controllers Executable Builder"
echo "======================================"
echo ""

# Get script directory
WORKING_DIR="$( cd "$( dirname "${BASH_SOURCE[0]}" )" && pwd )"
cd "$WORKING_DIR"
cd ..

echo "Working directory: $(pwd)"
echo ""

# Prefer the explicitly selected environment, then the setup.sh environment.
BUILD_VENV="${NOCA_BUILD_VENV:-venv}"
if [ -z "${NOCA_BUILD_VENV:-}" ] && [ ! -d "$BUILD_VENV" ] && [ -d .venv ]; then BUILD_VENV=.venv; fi
if [ ! -d "$BUILD_VENV" ]; then
    echo "ERROR: Virtual environment not found!"
    echo "Please run setup.sh first."
    exit 1
fi

# Activate virtual environment
echo "Activating virtual environment..."
source "$BUILD_VENV/bin/activate"

# Install PyInstaller if not already installed
echo "Installing PyInstaller..."
if [ "${NOCA_SKIP_BUILD_INSTALL:-0}" != 1 ]; then
    python -m pip install -r requirements.txt -r computer_controller/requirements-build.txt
fi
python scripts/verify_build_security.py --output build/security-inventory.json
export PYINSTALLER_CONFIG_DIR="${PYINSTALLER_CONFIG_DIR:-$PWD/build/pyinstaller-cache}"

echo ""
echo "Browser binaries are not bundled; Linux packages provision host Chromium through noca-host-setup.sh."

# Create dist directory if it doesn't exist
mkdir -p dist

echo ""
echo "Building executables..."
echo "----------------------"

# The browser service uses CDP directly; no Playwright driver is bundled.
echo "Building Browser Service..."
python -m PyInstaller scripts/browser_controller_linux.spec --clean --noconfirm
echo "✓ Browser Controller built successfully"

# Build Computer Controller
echo "Building Computer Controller..."
python -m PyInstaller computer_controller/packaging/computer_controller.spec --clean --noconfirm
echo "✓ Computer Controller built successfully"

# Build Terminal Controller
echo "Building Terminal Controller..."
python -m PyInstaller scripts/terminal_controller.spec --clean --noconfirm
echo "✓ Terminal Controller built successfully"

python scripts/verify_build_security.py --artifacts dist --output build/security-inventory.json

echo ""
echo "======================================"
echo "Build Complete!"
echo "======================================"
echo ""
echo "Executables created in dist/ directory:"
echo "  - browser_controller (browser binary host-provisioned)"
echo "  - computer_controller"
echo "  - terminal_controller"
echo ""
echo "You can now run these executables directly or use ./run_executables.sh"
echo "On packaged Linux hosts, run sudo -E ./noca-host-setup.sh once before ./run_executables.sh."
echo ""
echo "Target launchers will detect host Chromium and set browser environment variables."
echo ""

# Deactivate virtual environment
deactivate
