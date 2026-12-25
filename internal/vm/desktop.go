// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"strings"
	"text/template"
)

type DesktopInstallOptions struct {
	Username string
	HomeDir  string
}

type DesktopProvisionResult struct {
	OS              string
	DesktopType     string
	DesktopHost     string
	DesktopPort     int
	DesktopPassword string
	DesktopWebURL   string
}

// Ubuntu's ARM64 chromium-browser package invokes snap in its pre-install
// script. Debian uses native chromium. APT's Acquire::Retries does not retry
// a failed Snap Store download, so Ubuntu also needs bounded package retries.
const desktopChromiumInstaller = `install_chromium_content_provider() (
    local provider="$1" staging
    if snap install "$provider"; then
        return 0
    fi
    # Snap's signed-download API can remain available when the daemon's
    # refresh/install request times out. Keep assertion verification mandatory.
    staging=$(mktemp -d /tmp/noca-snap.XXXXXXXX) || return 1
    trap 'rm -rf -- "$staging"' EXIT
    cd "$staging" || return 1
    snap download "$provider" --basename provider || return 1
    snap ack "$staging/provider.assert" || return 1
    snap install "$staging/provider.snap" || return 1
    snap switch --channel=latest/stable "$provider"
)

repair_chromium_content_dependencies() {
    local manifest="${1:-/snap/chromium/current/meta/snap.yaml}" providers provider
    # A failed snap transaction can leave Chromium installed without its
    # default content providers. Read their names from the installed snap so
    # GNOME/Mesa release changes do not require a hard-coded dependency list.
    [ -r "$manifest" ] || return 0
    providers=$(awk '$1 == "default-provider:" {split($2, parts, ":"); print parts[1]}' "$manifest" | sort -u) || return 1
    while IFS= read -r provider; do
        [ -n "$provider" ] || continue
        [[ "$provider" =~ ^[a-z0-9][a-z0-9-]*$ ]] || return 1
        if ! snap list "$provider" >/dev/null 2>&1; then
            install_chromium_content_provider "$provider" || return 1
        fi
    done <<< "$providers"
}

verify_desktop_chromium() {
    local version
    version=$(timeout 60 "$1" --version 2>&1) || { printf '%s\n' "$version" >&2; return 1; }
    printf '%s\n' "$version"
    printf '%s\n' "$version" | grep -E '^Chromium [0-9]+\.' >/dev/null || {
        echo 'Chromium did not return a valid version' >&2
        return 1
    }
}

install_ubuntu_chromium() {
    local attempt status
    for attempt in 1 2 3; do
        if apt-get install -y chromium-browser -o Acquire::Retries=3; then
            if repair_chromium_content_dependencies && verify_desktop_chromium chromium-browser; then
                return 0
            fi
            status=1
        else
            status=$?
        fi
        if [ "$attempt" -eq 3 ]; then
            printf 'NOCA_DESKTOP_STAGE=chromium_retry_exhausted\n'
            echo "Chromium installation failed after 3 attempts; check Ubuntu and Snap Store connectivity" >&2
            return "$status"
        fi
        echo "Retrying Chromium package/snap installation (attempt $((attempt + 1)) of 3)" >&2
        sleep "$((attempt * 5))"
    done
}

install_debian_chromium() {
    if [ "${ID:-}" = ubuntu ]; then
        install_ubuntu_chromium
    else
        apt-get install -y chromium -o Acquire::Retries=3 || return $?
        verify_desktop_chromium chromium
    fi
}
`

// Only use this diagnostic trap in scripts without credentials.
const desktopPublicPreamble = `set -Eeuo pipefail
trap 'status=$?; printf "Command failed (exit %s): %s\n" "$status" "$BASH_COMMAND" >&2' ERR
`

const desktopInstallTemplate = desktopPublicPreamble + desktopChromiumInstaller + `
printf 'NOCA_DESKTOP_STAGE=os\n'

if [ ! -r /etc/os-release ]; then
    echo "Unsupported Linux desktop target: /etc/os-release is missing" >&2
    exit 1
fi

. /etc/os-release
desktop_ids="$(printf '%s %s' "${ID:-}" "${ID_LIKE:-}" | tr '[:upper:]' '[:lower:]')"

has_desktop_id() {
    case " $desktop_ids " in
        *" $1 "*) return 0 ;;
        *) return 1 ;;
    esac
}

install_debian_desktop() {
    export DEBIAN_FRONTEND=noninteractive
    apt-get update -o Acquire::Retries=3 -o APT::Update::Error-Mode=any
    apt-get install -y xfce4 xfce4-goodies xfce4-terminal dbus-x11 x11-xserver-utils tigervnc-standalone-server tigervnc-tools novnc python3-websockify build-essential curl git imagemagick lsof maim net-tools python3 python3-pip python3-tk python3-venv scrot xauth xdotool xfce4-screenshooter xterm xdg-utils shared-mime-info desktop-file-utils libglib2.0-bin exo-utils epiphany-browser
    case "$(uname -m)" in
        aarch64|arm64)
            printf 'NOCA_DESKTOP_STAGE=chromium\n'
            install_debian_chromium
            ;;
    esac
}

install_fedora_desktop() {
    pkg=dnf
    if ! command -v dnf >/dev/null 2>&1; then
        pkg=yum
    fi
    "$pkg" install -y @xfce-desktop-environment xfce4-session xfce4-terminal xfce4-settings xfwm4 tigervnc-server novnc websockify xdg-utils shared-mime-info desktop-file-utils glib2 exo epiphany gcc gcc-c++ make curl git ImageMagick lsof net-tools python3 python3-pip python3-tkinter python3-virtualenv xauth xdotool scrot xterm || \
    "$pkg" install -y xfce4-session xfce4-terminal xfce4-settings xfwm4 tigervnc-server novnc websockify xdg-utils shared-mime-info desktop-file-utils glib2 exo epiphany gcc gcc-c++ make curl git ImageMagick lsof net-tools python3 python3-pip python3-tkinter python3-virtualenv xauth xdotool scrot xterm
}

install_arch_desktop() {
    pacman -Sy --noconfirm --needed xfce4 xfce4-goodies tigervnc novnc websockify xdg-utils shared-mime-info desktop-file-utils glib2 exo epiphany base-devel curl git imagemagick lsof net-tools python python-pip tk python-virtualenv xorg-xauth xdotool scrot xterm
}

install_suse_desktop() {
    zypper --non-interactive refresh
    zypper --non-interactive install -t pattern xfce || true
    zypper --non-interactive install patterns-xfce-xfce xfce4-session xfce4-terminal xfce4-settings xfwm4 tigervnc novnc python3-websockify xdg-utils shared-mime-info desktop-file-utils glib2-tools exo epiphany gcc gcc-c++ make curl git ImageMagick lsof net-tools python3 python3-pip python3-tk python3-virtualenv xauth xdotool scrot xterm || \
    zypper --non-interactive install xfce4-session xfce4-terminal xfce4-settings xfwm4 tigervnc novnc websockify xdg-utils shared-mime-info desktop-file-utils glib2-tools exo epiphany gcc gcc-c++ make curl git ImageMagick lsof net-tools python3 python3-pip python3-tk python3-virtualenv xauth xdotool scrot xterm
}

printf 'NOCA_DESKTOP_STAGE=packages\n'
if has_desktop_id debian || has_desktop_id ubuntu; then
    install_debian_desktop
elif has_desktop_id fedora || has_desktop_id rhel || has_desktop_id centos || has_desktop_id rocky || has_desktop_id almalinux; then
    install_fedora_desktop
elif has_desktop_id arch || has_desktop_id manjaro; then
    install_arch_desktop
elif has_desktop_id opensuse || has_desktop_id opensuse-leap || has_desktop_id opensuse-tumbleweed || has_desktop_id sles || has_desktop_id suse; then
    install_suse_desktop
else
    echo "Unsupported Linux desktop target ${ID:-unknown}; supported families: Debian/Ubuntu, Fedora/RHEL, Arch/Manjaro, openSUSE/SLES" >&2
    exit 1
fi

printf 'NOCA_DESKTOP_STAGE=desktop_tools\n'
command -v xdg-open >/dev/null 2>&1 || { echo "Desktop provisioning failed: xdg-open was not installed" >&2; exit 1; }
command -v vncserver >/dev/null 2>&1 || { echo "Desktop provisioning failed: vncserver was not installed" >&2; exit 1; }

install -d -o {{.Username}} -g {{.Username}} -m 700 {{.HomeDir}}/.vnc
printf 'NOCA_DESKTOP_STAGE=service_configuration\n'
user_uid="$(id -u {{.Username}})"
cat >{{.HomeDir}}/.vnc/xstartup <<'EOF'
#!/bin/sh
unset SESSION_MANAGER
unset DBUS_SESSION_BUS_ADDRESS
[ -r "$HOME/.Xresources" ] && xrdb "$HOME/.Xresources"
export DISPLAY=:1
export XAUTHORITY="$HOME/.Xauthority"
export XDG_RUNTIME_DIR="/run/user/$(id -u)"
export XDG_SESSION_DESKTOP=xfce
export XDG_CURRENT_DESKTOP=XFCE
export DESKTOP_SESSION=xfce
if command -v dbus-launch >/dev/null 2>&1; then
    exec dbus-launch --exit-with-session startxfce4
fi
echo "warning: dbus-launch is unavailable; starting Xfce without a session bus" >&2
exec startxfce4
EOF
chown {{.Username}}:{{.Username}} {{.HomeDir}}/.vnc/xstartup
chmod 0755 {{.HomeDir}}/.vnc/xstartup
cat >{{.HomeDir}}/.vnc/config <<'EOF'
session=xfce4-session
geometry=1920x1080
depth=24
localhost=no
alwaysshared
EOF
chown {{.Username}}:{{.Username}} {{.HomeDir}}/.vnc/config
chmod 0644 {{.HomeDir}}/.vnc/config
cat >/etc/tmpfiles.d/noca-vnc.conf <<EOF
d /run/user/$user_uid 0700 {{.Username}} {{.Username}} -
EOF
install -d -o {{.Username}} -g {{.Username}} -m 700 "/run/user/$user_uid"
cat >/etc/systemd/system/noca-vnc.service <<'EOF'
[Unit]
Description=TigerVNC desktop on :1 for NOCA
After=network.target systemd-user-sessions.service
[Service]
Type=forking
User={{.Username}}
Group={{.Username}}
WorkingDirectory={{.HomeDir}}
Environment=HOME={{.HomeDir}}
Environment=USER={{.Username}}
Environment=DISPLAY=:1
Environment=XAUTHORITY={{.HomeDir}}/.Xauthority
Environment=XDG_RUNTIME_DIR=/run/user/USER_UID_PLACEHOLDER
Environment=XDG_CURRENT_DESKTOP=XFCE
Environment=XDG_SESSION_DESKTOP=xfce
Environment=DESKTOP_SESSION=xfce
PIDFile={{.HomeDir}}/.vnc/%H:1.pid
ExecStartPre=+/usr/bin/systemd-tmpfiles --create /etc/tmpfiles.d/noca-vnc.conf
ExecStartPre=-/usr/bin/vncserver -kill :1
ExecStart=/usr/bin/vncserver :1 -geometry 1920x1080 -depth 24 -localhost no
ExecStop=/usr/bin/vncserver -kill :1
Restart=on-failure
RestartSec=5
[Install]
WantedBy=multi-user.target
EOF
sed -i "s|USER_UID_PLACEHOLDER|$user_uid|g" /etc/systemd/system/noca-vnc.service
cat >/etc/systemd/system/noca-novnc.service <<'EOF'
[Unit]
Description=noVNC web desktop for NOCA
After=network.target noca-vnc.service
Requires=noca-vnc.service
[Service]
Type=simple
ExecStart=/usr/bin/websockify --web=/usr/share/novnc 0.0.0.0:6080 localhost:5901
Restart=on-failure
RestartSec=5
[Install]
WantedBy=multi-user.target
EOF
cat >/etc/profile.d/noca-display.sh <<'EOF'
export DISPLAY=:1
export XAUTHORITY={{.HomeDir}}/.Xauthority
export XDG_CURRENT_DESKTOP=XFCE
export XDG_SESSION_DESKTOP=xfce
export DESKTOP_SESSION=xfce
export XDG_RUNTIME_DIR=/run/user/$(id -u)
EOF
chmod 0644 /etc/profile.d/noca-display.sh

printf 'NOCA_DESKTOP_STAGE=browser_defaults\n'
browser_desktop=""
for candidate in org.gnome.Epiphany.desktop epiphany.desktop firefox.desktop; do
    if [ -f "/usr/share/applications/$candidate" ]; then
        browser_desktop="$candidate"
        break
    fi
done
if [ -z "$browser_desktop" ]; then
    echo "Desktop provisioning failed: no supported visible browser desktop file found; expected Epiphany or native Firefox" >&2
    exit 1
fi

if command -v update-desktop-database >/dev/null 2>&1; then
    update-desktop-database /usr/share/applications || true
fi
if command -v update-mime-database >/dev/null 2>&1; then
    update-mime-database /usr/share/mime || true
fi

run_as_desktop_user() {
    su -s /bin/sh {{.Username}} -c "HOME='{{.HomeDir}}' XDG_RUNTIME_DIR='/run/user/$user_uid' XDG_CURRENT_DESKTOP=XFCE XDG_SESSION_DESKTOP=xfce DESKTOP_SESSION=xfce $1"
}

run_as_desktop_user "mkdir -p \"{{.HomeDir}}/.config\""
run_as_desktop_user "xdg-mime default '$browser_desktop' x-scheme-handler/http"
run_as_desktop_user "xdg-mime default '$browser_desktop' x-scheme-handler/https"
run_as_desktop_user "xdg-mime default '$browser_desktop' text/html"
if command -v xdg-settings >/dev/null 2>&1; then
    run_as_desktop_user "xdg-settings set default-web-browser '$browser_desktop'" || true
fi
if command -v exo-preferred-applications >/dev/null 2>&1; then
    run_as_desktop_user "xfconf-query -c xfce4-mime-settings -p /last/window-width -n -t int -s 640" || true
fi
if command -v xfconf-query >/dev/null 2>&1; then
    run_as_desktop_user "xfconf-query -c xfce4-mime-settings -p /default-web-browser -n -t string -s '$browser_desktop'" || true
    run_as_desktop_user "xfconf-query -c xfce4-mime-settings -p /helpers/WebBrowser -n -t string -s '$browser_desktop'" || true
fi

http_default="$(run_as_desktop_user "xdg-mime query default x-scheme-handler/http" || true)"
https_default="$(run_as_desktop_user "xdg-mime query default x-scheme-handler/https" || true)"
if [ "$http_default" != "$browser_desktop" ] || [ "$https_default" != "$browser_desktop" ]; then
    echo "Desktop provisioning failed: xdg-mime did not persist browser defaults; http=$http_default https=$https_default expected=$browser_desktop" >&2
    exit 1
fi

`

const desktopStartScript = desktopPublicPreamble + `
printf 'NOCA_DESKTOP_STAGE=service_startup\n'
systemctl daemon-reload
systemctl enable --now noca-vnc.service noca-novnc.service
systemctl is-active --quiet noca-vnc.service
systemctl is-active --quiet noca-novnc.service
`

const desktopRestartScript = desktopPublicPreamble + `printf 'NOCA_DESKTOP_STAGE=service_startup\n'
systemctl restart noca-vnc.service noca-novnc.service
systemctl is-active --quiet noca-vnc.service
systemctl is-active --quiet noca-novnc.service
`

// Translate public provisioning markers into readable failure stages.
// Arbitrary marker values are never used as stage labels.
func desktopProvisionFailureStage(output string) string {
	stages := map[string]string{
		"os":                       "OS detection",
		"packages":                 "desktop package installation",
		"chromium":                 "Chromium installation",
		"chromium_retry_exhausted": "Chromium package/snap installation after 3 attempts; check Ubuntu and Snap Store connectivity",
		"desktop_tools":            "desktop tool validation",
		"vnc_credentials":          "VNC credential setup",
		"service_configuration":    "desktop service configuration",
		"browser_defaults":         "default browser configuration",
		"service_startup":          "VNC/noVNC service startup",
	}
	stage := ""
	for _, line := range strings.Split(output, "\n") {
		if key, ok := strings.CutPrefix(strings.TrimSpace(line), "NOCA_DESKTOP_STAGE="); ok {
			if label, known := stages[key]; known {
				stage = label
			}
		}
	}
	return stage
}

func BuildDesktopInstallScript(opts DesktopInstallOptions) (string, error) {
	if opts.Username == "" || opts.HomeDir == "" {
		return "", fmt.Errorf("desktop install username and home directory are required")
	}

	var buf bytes.Buffer
	if err := template.Must(template.New("desktop-install").Parse(desktopInstallTemplate)).Execute(&buf, opts); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// This script contains a credential and must only use the private stdin runner.
// Service startup is deliberately separate so its diagnostics can be reported.
func desktopCredentialScript(opts DesktopInstallOptions, password string) string {
	return fmt.Sprintf(`set -euo pipefail
umask 077
install -d -o %s -g %s -m 700 %s/.vnc
printf '%%s' '%s' | base64 -d | vncpasswd -f > %s/.vnc/passwd
chown %s:%s %s/.vnc/passwd
chmod 600 %s/.vnc/passwd
`, shellQuote(opts.Username), shellQuote(opts.Username), shellQuote(opts.HomeDir),
		base64.StdEncoding.EncodeToString([]byte(password)), shellQuote(opts.HomeDir),
		shellQuote(opts.Username), shellQuote(opts.Username), shellQuote(opts.HomeDir), shellQuote(opts.HomeDir))
}
