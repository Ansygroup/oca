// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDesktopChromiumSelectsDistributionPackage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Bash package installer")
	}
	for _, tc := range []struct {
		name, id, aptStatus, version, want, forbidden string
		exit                                          int
	}{
		{"ubuntu", "ubuntu", "0", "Chromium 157.0.0.0 snap", "apt:install -y chromium-browser -o Acquire::Retries=3\nsnap-repair\nversion:chromium-browser\n", "version:chromium\n", 0},
		{"debian", "debian", "0", "Chromium 157.0.0.0", "apt:install -y chromium -o Acquire::Retries=3\nversion:chromium\n", "snap", 0},
		{"debian-apt-failure", "debian", "100", "Chromium 157.0.0.0", "apt:install -y chromium -o Acquire::Retries=3\n", "version:", 100},
		{"debian-invalid-version", "debian", "0", "browser runtime is missing", "version:chromium\n", "snap", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := "set -euo pipefail\n" + desktopChromiumInstaller + `
ID=$1
apt_status=$2
browser_version=$3
apt-get() { printf 'apt:%s\n' "$*"; return "$apt_status"; }
timeout() { shift; "$@"; }
chromium() { printf 'version:chromium\n%s\n' "$browser_version"; }
chromium-browser() { printf 'version:chromium-browser\n%s\n' "$browser_version"; }
repair_chromium_content_dependencies() { echo snap-repair; }
snap() { echo 'ERROR: unexpected snap command'; return 99; }
install_debian_chromium
`
			command := exec.Command("bash", "-c", script, "fixture", tc.id, tc.aptStatus, tc.version)
			output, err := command.CombinedOutput()
			if command.ProcessState == nil || command.ProcessState.ExitCode() != tc.exit {
				t.Fatalf("unexpected installer result: %v: %s", err, output)
			}
			if !strings.Contains(string(output), tc.want) || strings.Contains(string(output), tc.forbidden) {
				t.Fatalf("wrong distribution path: %s", output)
			}
		})
	}
}

func TestDesktopChromiumRetriesSnapFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Bash package installer")
	}
	for _, tc := range []struct {
		name, failures, attempts string
		exit                     int
		brokenBrowser            bool
	}{
		{"success", "0", "1", 0, false},
		{"transient-snap-download", "2", "3", 0, false},
		{"persistent-failure", "3", "3", 100, false},
		{"zero-exit-broken-browser", "0", "3", 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runDesktopChromiumRetryCase(t, tc.failures, tc.attempts, tc.exit, tc.brokenBrowser)
		})
	}
}

func runDesktopChromiumRetryCase(t *testing.T, failures, attempts string, wantExit int, brokenBrowser bool) {
	t.Helper()
	dir := t.TempDir()
	counter := filepath.Join(dir, "count")
	for name, content := range map[string]string{
		"count":            "0",
		"sleep":            "#!/bin/sh\nexit 0\n",
		"timeout":          "#!/bin/sh\nshift\nexec \"$@\"\n",
		"chromium-browser": "#!/bin/sh\nprintf '%s\\n' \"$NOCA_TEST_BROWSER_VERSION\"\n",
		"apt-get": `#!/bin/sh
count=$(cat "$NOCA_TEST_APT_COUNT")
count=$((count + 1))
printf '%s' "$count" > "$NOCA_TEST_APT_COUNT"
if [ "$count" -le "$NOCA_TEST_APT_FAILURES" ]; then
  echo 'dpkg: chromium pre-installation failed: Snap Store HTTP 408' >&2
  exit 100
fi
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("NOCA_TEST_APT_COUNT", counter)
	t.Setenv("NOCA_TEST_APT_FAILURES", failures)
	version := "Chromium 157.0.0.0 snap"
	if brokenBrowser {
		version = "Content snap command-chain not found: ensure slot is connected"
	}
	t.Setenv("NOCA_TEST_BROWSER_VERSION", version)
	command := exec.Command("bash", "-c", "set -euo pipefail\n"+desktopChromiumInstaller+"\nrepair_chromium_content_dependencies() { return 0; }\nID=ubuntu\ninstall_debian_chromium")
	output, err := command.CombinedOutput()
	if command.ProcessState == nil || command.ProcessState.ExitCode() != wantExit {
		t.Fatalf("unexpected installer result: %v, %s", err, output)
	}
	if wantExit != 0 && !strings.Contains(desktopProvisionFailureStage(string(output)), "after 3 attempts") {
		t.Fatal("exhausted retries did not produce a safe actionable diagnostic")
	}
	count, err := os.ReadFile(counter)
	if err != nil || string(count) != attempts {
		t.Fatalf("attempts = %q, %v; want %s", count, err, attempts)
	}
}

func TestDesktopChromiumRepairsDeclaredContentProviders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Bash package installer")
	}
	dir := t.TempDir()
	manifest := filepath.Join(dir, "snap.yaml")
	trace := filepath.Join(dir, "installed")
	if err := os.WriteFile(manifest, []byte("plugs:\n  runtime:\n    default-provider: runtime-one\n  duplicate:\n    default-provider: runtime-one:slot\n  themes:\n    default-provider: themes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixture := `#!/bin/sh
case "$1:$2" in
  list:themes) exit 0 ;;
  list:runtime-one) test -f "$NOCA_TEST_SNAP_TRACE" ;;
  install:runtime-one) printf '%s\n' "$2" >> "$NOCA_TEST_SNAP_TRACE" ;;
  *) exit 99 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "snap"), []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("NOCA_TEST_SNAP_TRACE", trace)
	for range 2 {
		command := exec.Command("bash", "-c", "set -euo pipefail\n"+desktopChromiumInstaller+"\nrepair_chromium_content_dependencies \"$1\"", "fixture", manifest)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("content repair failed: %v: %s", err, output)
		}
	}
	installed, err := os.ReadFile(trace)
	if err != nil || string(installed) != "runtime-one\n" {
		t.Fatalf("unexpected dependencies installed: %q, %v", installed, err)
	}
	if err := os.WriteFile(manifest, []byte("default-provider: --invalid-option\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("bash", "-c", desktopChromiumInstaller+"\nrepair_chromium_content_dependencies \"$1\"", "fixture", manifest)
	if err := command.Run(); err == nil {
		t.Fatal("accepted an invalid provider name")
	}
}

func TestDesktopChromiumFallbackRequiresSignedAssertion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Bash package installer")
	}
	for _, rejectAssertion := range []bool{false, true} {
		t.Run(fmt.Sprintf("reject-assertion-%t", rejectAssertion), func(t *testing.T) {
			runDesktopChromiumAssertionCase(t, rejectAssertion)
		})
	}
}

func runDesktopChromiumAssertionCase(t *testing.T, rejectAssertion bool) {
	t.Helper()
	dir := t.TempDir()
	fixture := `#!/bin/sh
case "$1" in
  install)
    if [ "$2" = runtime-one ]; then exit 1; fi
    test -f "$NOCA_TEST_SNAP_STATE/verified" || exit 99
    test -f "$2" || exit 98
    touch "$NOCA_TEST_SNAP_STATE/installed"
    ;;
  download)
    test "$2" = runtime-one && test "$3" = --basename && test "$4" = provider || exit 97
    pwd > "$NOCA_TEST_SNAP_STATE/staging"
    printf 'signed assertion' > "$4.assert"
    printf 'signed payload' > "$4.snap"
    ;;
  ack)
    test "$NOCA_TEST_REJECT_ASSERTION" = false || exit 96
    test -f "$2" || exit 95
    touch "$NOCA_TEST_SNAP_STATE/verified"
    ;;
  switch)
    test "$2" = --channel=latest/stable && test "$3" = runtime-one || exit 93
    test -f "$NOCA_TEST_SNAP_STATE/installed" || exit 92
    touch "$NOCA_TEST_SNAP_STATE/tracked"
    ;;
  *) exit 94 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "snap"), []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("NOCA_TEST_SNAP_STATE", dir)
	t.Setenv("NOCA_TEST_REJECT_ASSERTION", fmt.Sprint(rejectAssertion))
	command := exec.Command("bash", "-c", desktopChromiumInstaller+"\ninstall_chromium_content_provider runtime-one")
	output, err := command.CombinedOutput()
	if (err != nil) != rejectAssertion {
		t.Fatalf("unexpected assertion result: %v: %s", err, output)
	}
	_, installedErr := os.Stat(filepath.Join(dir, "installed"))
	if (installedErr == nil) == rejectAssertion {
		t.Fatal("installation did not respect assertion verification")
	}
	_, trackingErr := os.Stat(filepath.Join(dir, "tracked"))
	if (trackingErr == nil) == rejectAssertion {
		t.Fatal("verified installation did not restore stable-channel updates")
	}
	staging, err := os.ReadFile(filepath.Join(dir, "staging"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(strings.TrimSpace(string(staging))); !os.IsNotExist(err) {
		t.Fatal("download staging directory was not removed", err)
	}
}

func TestDesktopServiceScriptsRequireBothServicesActive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Bash provisioning scripts")
	}
	for name, script := range map[string]string{"start": desktopStartScript, "restart": desktopRestartScript} {
		for _, inactive := range []string{"", "noca-vnc.service", "noca-novnc.service", "both"} {
			t.Run(name+"/inactive="+inactive, func(t *testing.T) {
				// Model systemctl is-active: success if any requested unit is active.
				fixture := `systemctl() {
    if [ "$1" != is-active ]; then return 0; fi
    shift 2
    for unit in "$@"; do
        if [ "$unit" != "$inactive" ] && [ "$inactive" != both ]; then
            return 0
        fi
    done
    return 3
}
inactive=$1
`
				command := exec.Command("bash", "-c", fixture+script+"\necho provisioning-success\n", "fixture", inactive)
				output, err := command.CombinedOutput()
				wantSuccess := inactive == ""
				if (err == nil) != wantSuccess || strings.Contains(string(output), "provisioning-success") != wantSuccess {
					t.Fatalf("inactive=%q: error=%v, output=%s; want success=%t", inactive, err, output, wantSuccess)
				}
			})
		}
	}
}

func TestBuildDesktopInstallScriptIncludesXFCEAndTigerVNC(t *testing.T) {
	script, err := BuildDesktopInstallScript(DesktopInstallOptions{
		Username: "ubuntu",
		HomeDir:  "/home/ubuntu",
	})
	if err != nil {
		t.Fatalf("BuildDesktopInstallScript() error = %v", err)
	}

	for _, fragment := range []string{
		"apt-get update -o Acquire::Retries=3 -o APT::Update::Error-Mode=any",
		"apt-get install -y xfce4 xfce4-goodies xfce4-terminal dbus-x11 x11-xserver-utils tigervnc-standalone-server tigervnc-tools novnc python3-websockify",
		"xdg-utils shared-mime-info desktop-file-utils libglib2.0-bin exo-utils epiphany-browser",
		`case "$(uname -m)" in`,
		"apt-get install -y chromium-browser",
		"ExecStart=/usr/bin/vncserver :1 -geometry 1920x1080 -depth 24 -localhost no",
		"Environment=XDG_RUNTIME_DIR=/run/user/USER_UID_PLACEHOLDER",
		"ExecStartPre=+/usr/bin/systemd-tmpfiles --create /etc/tmpfiles.d/noca-vnc.conf",
	} {
		if !strings.Contains(script, fragment) {
			t.Fatalf("script missing %q\n%s", fragment, script)
		}
	}
}

func TestBuildDesktopInstallScriptIncludesLinuxPackageFamilies(t *testing.T) {
	script, err := BuildDesktopInstallScript(DesktopInstallOptions{
		Username: "ubuntu",
		HomeDir:  "/home/ubuntu",
	})
	if err != nil {
		t.Fatalf("BuildDesktopInstallScript() error = %v", err)
	}

	for _, fragment := range []string{
		"install_debian_desktop()",
		"install_fedora_desktop()",
		"install_arch_desktop()",
		"install_suse_desktop()",
		"dnf",
		"yum",
		"pacman -Sy --noconfirm --needed",
		"zypper --non-interactive install",
		"Unsupported Linux desktop target",
		"supported families: Debian/Ubuntu, Fedora/RHEL, Arch/Manjaro, openSUSE/SLES",
	} {
		if !strings.Contains(script, fragment) {
			t.Fatalf("script missing %q\n%s", fragment, script)
		}
	}
}

func TestBuildDesktopInstallScriptIncludesNoVNC(t *testing.T) {
	script, err := BuildDesktopInstallScript(DesktopInstallOptions{
		Username: "ubuntu",
		HomeDir:  "/home/ubuntu",
	})
	if err != nil {
		t.Fatalf("BuildDesktopInstallScript() error = %v", err)
	}

	for _, fragment := range []string{
		"novnc python3-websockify",
		"cat >/etc/systemd/system/noca-novnc.service <<'EOF'",
		"ExecStart=/usr/bin/websockify --web=/usr/share/novnc 0.0.0.0:6080 localhost:5901",
		"Requires=noca-vnc.service",
	} {
		if !strings.Contains(script, fragment) {
			t.Fatalf("script missing %q\n%s", fragment, script)
		}
	}
}

func TestBuildDesktopInstallScriptConfiguresDBusXDGAndVisibleBrowser(t *testing.T) {
	script, err := BuildDesktopInstallScript(DesktopInstallOptions{
		Username: "ubuntu",
		HomeDir:  "/home/ubuntu",
	})
	if err != nil {
		t.Fatalf("BuildDesktopInstallScript() error = %v", err)
	}

	for _, fragment := range []string{
		"command -v xdg-open",
		"exec dbus-launch --exit-with-session startxfce4",
		"org.gnome.Epiphany.desktop epiphany.desktop firefox.desktop",
		"xdg-mime default '$browser_desktop' x-scheme-handler/http",
		"xdg-mime default '$browser_desktop' x-scheme-handler/https",
		"xdg-mime default '$browser_desktop' text/html",
		"xdg-settings set default-web-browser '$browser_desktop'",
		"update-desktop-database /usr/share/applications",
		"update-mime-database /usr/share/mime",
		"xdg-mime query default x-scheme-handler/http",
		"xdg-mime query default x-scheme-handler/https",
	} {
		if !strings.Contains(script, fragment) {
			t.Fatalf("script missing %q\n%s", fragment, script)
		}
	}
	if strings.Contains(script, "xdg-mime default chromium-browser.desktop") || strings.Contains(script, "xdg-settings set default-web-browser chromium-browser.desktop") {
		t.Fatalf("script configures Chromium as visible browser default:\n%s", script)
	}
}

func TestBuildDesktopInstallScriptUsesDetectedHomeDir(t *testing.T) {
	script, err := BuildDesktopInstallScript(DesktopInstallOptions{
		Username: "ubuntu",
		HomeDir:  "/srv/users/ubuntu",
	})
	if err != nil {
		t.Fatalf("BuildDesktopInstallScript() error = %v", err)
	}

	for _, fragment := range []string{
		"install -d -o ubuntu -g ubuntu -m 700 /srv/users/ubuntu/.vnc",
		"cat >/srv/users/ubuntu/.vnc/xstartup <<'EOF'",
		"WorkingDirectory=/srv/users/ubuntu",
		"Environment=HOME=/srv/users/ubuntu",
	} {
		if !strings.Contains(script, fragment) {
			t.Fatalf("script missing %q\n%s", fragment, script)
		}
	}
}
