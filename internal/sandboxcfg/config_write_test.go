// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandboxcfg

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ansy/oca/internal/openshell"
)

type configWriteRecorder struct{ args []string }

func (r *configWriteRecorder) Run(_ context.Context, args ...string) (openshell.Result, error) {
	r.args = args
	return openshell.Result{}, nil
}

func TestConfigFieldWritersShareLockAndPreserveConcurrentChanges(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is required")
	}
	input := "[services]\nbase_host = \"services-vm\"\n[parser]\nenabled = false\n[models.default]\nprofile_model = \"old\"\n"
	for name, script := range map[string]string{
		"services": BuildNativeServicesRewriteScript("10.0.0.1", "Authorization", "token", ServiceTLSCAPath),
		"parser":   BuildParserEnabledRewriteScript(true),
	} {
		t.Run(name, func(t *testing.T) {
			testConfigFieldWriterLock(t, python, input, name, script)
		})
	}
}

func testConfigFieldWriterLock(t *testing.T, python, input, name, script string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(input), 0o640); err != nil {
		t.Fatal(err)
	}
	script = strings.ReplaceAll(script, ConfigPath, path)
	const competitor = `import fcntl,os,subprocess,sys,time
from pathlib import Path
p=Path(sys.argv[1])
with open(str(p)+'.lock','a') as lock:
    fcntl.flock(lock,fcntl.LOCK_EX)
    child=subprocess.Popen(['sh','-c',sys.argv[2]],stdout=subprocess.PIPE,stderr=subprocess.PIPE)
    try:
        time.sleep(0.2)
        assert child.poll() is None, 'field writer bypassed config lock'
        # Replace the inode, just as profile/URL synchronization does.
        updated=p.with_suffix('.updated')
        updated.write_text(p.read_text().replace('profile_model = "old"','profile_model = "new"'))
        updated.chmod(0o640)
        os.replace(updated,p)
    finally:
        fcntl.flock(lock,fcntl.LOCK_UN)
        out,err=child.communicate(timeout=10)
assert child.returncode==0,err
assert 'profile_model = "new"' in p.read_text(),p.read_text()
assert p.stat().st_mode & 0o777==0o640
`
	if out, err := exec.CommandContext(t.Context(), python, "-c", competitor, path, script).CombinedOutput(); err != nil {
		t.Fatalf("concurrent field edit: %v\n%s", err, out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `base_host = "10.0.0.1"`
	if name == "parser" {
		want = "enabled = true"
	}
	if !strings.Contains(string(data), want) {
		t.Fatalf("field edit missing %q: %s", want, data)
	}
}

func TestFailedConfigFieldEditLeavesOriginalAndCleansTemporaryFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	input := "[models.default]\nmodel = 'untouched'\n"
	if err := os.WriteFile(path, []byte(input), 0o640); err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(BuildNativeServicesRewriteScript("10.0.0.1", "", "", ""), ConfigPath, path)
	if err := exec.CommandContext(t.Context(), "sh", "-c", script).Run(); err == nil {
		t.Fatal("missing services section accepted")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != input {
		t.Fatalf("failed edit changed original: %s, %v", data, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected only config and lock, got %v, %v", entries, err)
	}
}

func TestConfigReplacementLocksBeforeCheckingAndRejectsStaleWrite(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is required for the workload script test")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("original"), 0o640); err != nil {
		t.Fatal(err)
	}
	r := &configWriteRecorder{}
	if err := replaceSandboxConfig(t.Context(), r, "sandbox", path, []byte("original"), []byte("replacement")); err != nil {
		t.Fatal(err)
	}
	args := r.args[slices.Index(r.args, "--")+2:]
	const competingWriter = `import fcntl,os,subprocess,sys,time
from pathlib import Path
p=Path(sys.argv[3])
with open(str(p)+'.lock','a') as lock:
    fcntl.flock(lock,fcntl.LOCK_EX)
    child=subprocess.Popen([sys.executable,*sys.argv[1:]],stdout=subprocess.PIPE,stderr=subprocess.PIPE)
    try:
        time.sleep(0.2)
        assert child.poll() is None, 'replacement bypassed the lock'
        p.write_text('newer update')
    finally:
        fcntl.flock(lock,fcntl.LOCK_UN)
        out,err=child.communicate(timeout=10)
assert child.returncode!=0 and b'config changed' in err,err
assert p.read_text()=='newer update'
assert p.stat().st_mode & 0o777==0o640
`
	command := exec.CommandContext(t.Context(), python, append([]string{"-c", competingWriter}, args...)...)
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("concurrent config replacement: %v\n%s", err, out)
	}
	if err := replaceSandboxConfig(t.Context(), r, "sandbox", path, []byte("newer update"), []byte("replacement")); err != nil {
		t.Fatal(err)
	}
	args = r.args[slices.Index(r.args, "--")+2:]
	if out, err := exec.CommandContext(t.Context(), python, args...).CombinedOutput(); err != nil {
		t.Fatalf("uncontended config replacement: %v\n%s", err, out)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "replacement" {
		t.Fatalf("replacement = %q, error = %v", data, err)
	}
}
