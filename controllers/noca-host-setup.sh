#!/bin/bash

# NOCA Linux host prerequisite installer.
# Run this script with sudo/root before launching run_executables.sh as the
# desktop user.

set -euo pipefail

echo "======================================"
echo "NOCA Linux Host Setup"
echo "======================================"
echo ""

if [[ "$(uname -s)" != "Linux" ]]; then
    echo "This setup script is only needed on Linux."
    exit 0
fi

if [ "$(id -u)" -ne 0 ]; then
    echo "ERROR: noca-host-setup.sh must be run as root."
    echo "Run: sudo -E ./noca-host-setup.sh"
    exit 1
fi

APT_UPDATED=false

update_apt_metadata() {
    if [ "$APT_UPDATED" != true ]; then
        DEBIAN_FRONTEND=noninteractive apt-get update
        APT_UPDATED=true
    fi
}

package_installed() {
    local package="$1"

    if command -v dpkg-query >/dev/null 2>&1; then
        dpkg-query -W -f='${Status}' "$package" 2>/dev/null | grep -q "install ok installed"
        return $?
    fi

    if command -v rpm >/dev/null 2>&1; then
        rpm -q "$package" >/dev/null 2>&1
        return $?
    fi

    return 1
}

package_list_contains() {
    local package="$1"
    shift

    for existing in "$@"; do
        if [ "$existing" = "$package" ]; then
            return 0
        fi
    done

    return 1
}

apt_package_installable() {
    local package="$1"

    apt-cache policy "$package" 2>/dev/null | awk '
        $1 == "Candidate:" && $2 != "(none)" {
            found = 1
        }
        END {
            exit found ? 0 : 1
        }
    '
}

debian_asound_package() {
    if apt_package_installable libasound2; then
        echo "libasound2"
    else
        echo "libasound2t64"
    fi
}

add_missing_package() {
    local package="$1"

    if package_installed "$package"; then
        return 0
    fi

    if package_list_contains "$package" "${MISSING_PACKAGES[@]:-}"; then
        return 0
    fi

    MISSING_PACKAGES+=("$package")
}

install_packages() {
    if [ "$#" -eq 0 ]; then
        return 0
    fi

    if command -v apt-get >/dev/null 2>&1; then
        update_apt_metadata
        DEBIAN_FRONTEND=noninteractive apt-get install -y "$@"
        return $?
    fi

    if command -v dnf >/dev/null 2>&1; then
        dnf install -y "$@"
        return $?
    fi

    if command -v yum >/dev/null 2>&1; then
        yum install -y "$@"
        return $?
    fi

    echo "ERROR: no supported package manager found. Install manually: $*"
    return 1
}

has_browser() {
    HOST_BROWSER_EXEC=""
    if [ -n "${BROWSER_EXECUTABLE_PATH:-}" ] && [ -f "$BROWSER_EXECUTABLE_PATH" ]; then
        HOST_BROWSER_EXEC="$BROWSER_EXECUTABLE_PATH"
        return 0
    fi

    for candidate in /usr/bin/google-chrome-stable /usr/bin/google-chrome /usr/bin/chromium-browser /usr/bin/chromium /snap/bin/chromium; do
        if [ -f "$candidate" ]; then
            HOST_BROWSER_EXEC="$candidate"
            return 0
        fi
    done

    return 1
}

install_browser() {
    if has_browser; then
        echo "OK: Chrome/Chromium is already installed"
        return 0
    fi

    echo "Installing Chromium..."
    if command -v apt-get >/dev/null 2>&1; then
        install_packages chromium || install_packages chromium-browser || install_snap_chromium
    elif command -v dnf >/dev/null 2>&1 || command -v yum >/dev/null 2>&1; then
        install_packages chromium
    else
        echo "ERROR: no supported package manager found for Chromium install."
        return 1
    fi

    if ! has_browser; then
        echo "ERROR: Chromium install completed, but no supported browser executable was found."
        return 1
    fi

    echo "OK: Chrome/Chromium is installed"
}

install_snap_chromium() {
    if command -v snap >/dev/null 2>&1; then
        snap install chromium
        return $?
    fi

    return 1
}

prepare_snap_browser_home() {
    local browser="$HOST_BROWSER_EXEC" resolved desktop_user desktop_home home_root configured
    resolved=$(readlink -f "$browser" 2>/dev/null || printf '%s\n' "$browser")
    # Match both snap links and distro-provided chromium-browser shell wrappers.
    if [[ "$browser" != /snap/bin/* && "$browser" != /var/lib/snapd/snap/bin/* && "$resolved" != /snap/* && "$resolved" != /var/lib/snapd/* ]] \
        && ! grep -aqE '(^|/)(snap|snapd)( |/|$)|/snap/' "$browser"; then
        return 0
    fi

    desktop_user=${SUDO_USER:-}
    if [ -z "$desktop_user" ] || [ "$desktop_user" = root ]; then
        echo 'ERROR: run host setup with sudo as the desktop user so Snap can be prepared for that user.' >&2
        return 1
    fi
    desktop_home=$(getent passwd "$desktop_user" | cut -d: -f6)
    if [[ "$desktop_home" != /* ]] || [ ! -d "$desktop_home" ]; then
        echo "ERROR: desktop home is missing or invalid for $desktop_user: $desktop_home" >&2
        return 1
    fi
    desktop_home=$(cd -- "$desktop_home" && pwd -P)
    case "$desktop_home" in /home/*) return 0 ;; esac
    home_root=$(dirname -- "$desktop_home")
    if [[ "$home_root" = / || "$home_root" == *,* || "$home_root" == *$'\n'* ]]; then
        echo "ERROR: cannot configure Snap home root: $home_root" >&2
        return 1
    fi

    # An unset option is normal. Other read errors must not overwrite settings.
    if ! configured=$(LC_ALL=C snap get system homedirs 2>&1); then
        case "$configured" in
            *'has no "homedirs" configuration option'*) configured="" ;;
            *) printf 'ERROR: cannot read Snap home configuration: %s\n' "$configured" >&2; return 1 ;;
        esac
    fi
    case ",$configured," in *",$home_root,"*) return 0 ;; esac
    echo "Preparing Snap access to desktop homes under $home_root"
    if ! snap set system "homedirs=${configured:+$configured,}$home_root"; then
        echo 'ERROR: could not configure Snap custom homes; snapd 2.59 or newer is required.' >&2
        return 1
    fi
}

has_screenshot_tool() {
    for tool in scrot import xfce4-screenshooter gnome-screenshot maim; do
        if command -v "$tool" >/dev/null 2>&1; then
            return 0
        fi
    done

    return 1
}

install_screenshot_tool() {
    if has_screenshot_tool; then
        echo "OK: screenshot tool is already installed"
        return 0
    fi

    echo "Installing screenshot tool..."
    if command -v apt-get >/dev/null 2>&1; then
        for package in xfce4-screenshooter gnome-screenshot scrot imagemagick maim; do
            install_packages "$package" || true
            if has_screenshot_tool; then
                echo "OK: screenshot tool is installed"
                return 0
            fi
        done
    elif command -v dnf >/dev/null 2>&1 || command -v yum >/dev/null 2>&1; then
        for package in xfce4-screenshooter gnome-screenshot scrot ImageMagick maim; do
            install_packages "$package" || true
            if has_screenshot_tool; then
                echo "OK: screenshot tool is installed"
                return 0
            fi
        done
    fi

    echo "ERROR: could not install a screenshot tool."
    echo "Install one of: scrot, imagemagick, xfce4-screenshooter, gnome-screenshot, maim"
    return 1
}

enable_desktop_accessibility() {
    local desktop_user="${SUDO_USER:-}"

    if [ -z "$desktop_user" ] || [ "$desktop_user" = "root" ]; then
        echo "WARNING: could not identify the desktop user; Chromium accessibility was not enabled."
        return 0
    fi

    if ! id "$desktop_user" >/dev/null 2>&1 \
        || ! command -v runuser >/dev/null 2>&1 \
        || ! command -v dbus-run-session >/dev/null 2>&1 \
        || ! command -v gsettings >/dev/null 2>&1; then
        echo "WARNING: could not enable Chromium accessibility for desktop user $desktop_user."
        return 0
    fi

    # Chromium reads this setting at process startup before registering with
    # the desktop AT-SPI bus used by Computer Interaction.
    if runuser -u "$desktop_user" -- \
        dbus-run-session -- \
        gsettings set org.gnome.desktop.interface toolkit-accessibility true; then
        echo "OK: desktop accessibility is enabled for $desktop_user"
        return 0
    fi

    echo "WARNING: could not enable Chromium accessibility for desktop user $desktop_user."
}

MISSING_PACKAGES=()

if command -v apt-get >/dev/null 2>&1; then
    update_apt_metadata
    for package in \
        curl \
        lsof \
        x11-utils \
        x11-xserver-utils \
        dbus-x11 \
        xterm \
        wmctrl \
        xdotool \
        python3-tk \
        python3-dev \
        python3-gi \
        gir1.2-atspi-2.0 \
        libnss3 \
        libnspr4 \
        libatk-bridge2.0-0 \
        libatk1.0-0 \
        libatspi2.0-0 \
        libdrm2 \
        libxkbcommon0 \
        libgtk-3-0 \
        libgbm1 \
        "$(debian_asound_package)"; do
        add_missing_package "$package"
    done
elif command -v dnf >/dev/null 2>&1 || command -v yum >/dev/null 2>&1; then
    for package in \
        curl \
        lsof \
        xorg-x11-utils \
        xorg-x11-server-utils \
        dbus-x11 \
        xterm \
        wmctrl \
        xdotool \
        python3-tkinter \
        python3-devel \
        python3-gobject \
        nss \
        nspr \
        at-spi2-atk \
        at-spi2-core \
        mesa-dri-drivers \
        libxkbcommon \
        gtk3 \
        libXScrnSaver \
        alsa-lib; do
        add_missing_package "$package"
    done
else
    echo "ERROR: supported package manager not found. Expected apt-get, dnf, or yum."
    exit 1
fi

if [ "${#MISSING_PACKAGES[@]}" -gt 0 ]; then
    echo "Installing host packages: ${MISSING_PACKAGES[*]}"
    install_packages "${MISSING_PACKAGES[@]}"
else
    echo "OK: host packages are already installed"
fi

install_browser
prepare_snap_browser_home
install_screenshot_tool
enable_desktop_accessibility

echo ""
echo "======================================"
echo "NOCA Linux host setup complete"
echo "======================================"
echo "Next: run ./run_executables.sh as the desktop user, not with sudo."
