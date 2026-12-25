// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandbox"
)

func uploadFixture(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "test-skill")
	if err := os.MkdirAll(filepath.Join(p, "references"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "SKILL.md"), []byte("---\nname: test-skill\ndescription: Test upload discovery\n---\nRead references/input.txt.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "references", "input.txt"), []byte("resource"), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

type sandboxUploadCase struct {
	name, runtime, dest string
	skill, noIgnore     bool
}

func TestSandboxUploads(t *testing.T) {
	for _, tc := range []sandboxUploadCase{
		{"file", "native", "/app/workspace/input.txt", false, false},
		{"directory default", "native", "", false, true},
		{"directory explicit", "codex", "/app/workspace/uploads", false, false},
		{"native skill", "native", "/app/skills", true, true},
		{"codex skill", "codex", "/app/.codex-home/skills", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testSandboxUpload(t, tc)
		})
	}
}

func TestUploadSkillValidation(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"missing frontmatter", "text"},
		{"bad delimiter", "---\nname: test-skill\ndescription: test\n---bad\n"},
		{"null kind", "---\nname: test-skill\ndescription: test\nkind: null\n---\n"},
		{"null profiles", "---\nname: test-skill\ndescription: test\nprofiles: null\n---\n"},
		{"invalid yaml", "---\nname: [\n---\n"},
		{"mismatch", "---\nname: other\ndescription: test\n---\n"},
		{"empty description", "---\nname: test-skill\n---\n"},
		{"kind", "---\nname: test-skill\ndescription: test\nkind: other\n---\n"},
		{"profiles", "---\nname: test-skill\ndescription: test\nprofiles: [other]\n---\n"},
		{"empty profiles", "---\nname: test-skill\ndescription: test\nprofiles: []\n---\n"},
		{"nested profiles", "---\nname: test-skill\ndescription: test\nprofiles: [[terminal_use]]\n---\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := uploadFixture(t)
			if err := os.WriteFile(filepath.Join(p, "SKILL.md"), []byte(tc.body), 0644); err != nil {
				t.Fatal(err)
			}
			if err := validateUploadSkill(p, true); err == nil {
				t.Fatal("accepted invalid skill")
			}
		})
	}
	p := uploadFixture(t)
	if err := validateUploadSkill(p, true); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/outside", filepath.Join(p, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := validateUploadSkill(p, true); err == nil {
		t.Fatal("accepted symlink")
	}
}

func TestSandboxUploadFailures(t *testing.T) {
	for _, tc := range []struct {
		name, runtime, probe string
		errs                 []error
		wantCalls            int
	}{
		{"legacy", "legacy", "", nil, 0},
		{"probe failure", "native", "", []error{errors.New("no loader")}, 1},
		{"bad probe", "native", "relative", nil, 1},
		{"multiline probe", "native", "/app/skills\nnoise", nil, 1},
		{"mkdir failure", "codex", "", []error{errors.New("permission denied")}, 1},
		{"destination check failure", "codex", "", []error{nil, errors.New("destination exists")}, 2},
		{"upload failure", "codex", "", []error{nil, nil, errors.New("transfer failed")}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installTaskSandboxRecord(t, sandbox.Record{ID: "upload-test", Mode: "managed", AgentRuntime: tc.runtime})
			stubManagedGatewayManifest(t)
			fake := &fakeGatewayRuntime{result: openshell.Result{Stdout: tc.probe}, errs: tc.errs}
			old := resolveGatewayRuntime
			resolveGatewayRuntime = func(io.Writer) (gatewayCommandRunner, error) { return fake, nil }
			t.Cleanup(func() { resolveGatewayRuntime = old })
			var out bytes.Buffer
			if err := runSandboxUpload(context.Background(), &out, "upload-test", uploadFixture(t), "", true, true); err == nil {
				t.Fatal("expected failure")
			}
			if len(fake.argsHistory) != tc.wantCalls {
				t.Fatalf("calls=%v", fake.argsHistory)
			}
			if out.Len() != 0 {
				t.Fatal("success printed on failure")
			}
		})
	}
}

func TestSandboxUploadJSONAndWorkspace(t *testing.T) {
	installTaskSandboxRecord(t, sandbox.Record{ID: "upload-test", Mode: "managed", AgentRuntime: "codex", Workspace: "upload-workspace"})
	stubManagedGatewayManifest(t)
	fake := &fakeGatewayRuntime{}
	old := resolveGatewayRuntime
	resolveGatewayRuntime = func(io.Writer) (gatewayCommandRunner, error) { return fake, nil }
	oldOutput := output
	output = "json"
	t.Cleanup(func() { resolveGatewayRuntime = old; output = oldOutput })
	var out bytes.Buffer
	source := uploadFixture(t)
	if err := runSandboxUpload(context.Background(), &out, "upload-test", source, "", true, true); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["destination"] != "/app/.codex-home/skills/test-skill" || got["skill"] != true {
		t.Fatal(got)
	}
	for _, args := range fake.argsHistory {
		if args[5] != "upload-workspace" {
			t.Fatal(args)
		}
	}
}

// Exercise the actual Python probe against packages with and without a loader.
func TestNativeSkillsProbeLayouts(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is required to test the native path probe")
	}
	for _, layout := range []string{"adjacent-without-loader", "loader-override", "loader-environment", "unprepared"} {
		t.Run(layout, func(t *testing.T) {
			testNativeSkillsProbeLayout(t, python, layout)
		})
	}
}

func testSandboxUpload(t *testing.T, tc sandboxUploadCase) {
	t.Helper()
	installTaskSandboxRecord(t, sandbox.Record{ID: "upload-test", Mode: "managed", AgentRuntime: tc.runtime})
	stubManagedGatewayManifest(t)
	fake := &fakeGatewayRuntime{result: openshell.Result{Stdout: "/app/skills\n"}}
	old := resolveGatewayRuntime
	resolveGatewayRuntime = func(io.Writer) (gatewayCommandRunner, error) { return fake, nil }
	t.Cleanup(func() { resolveGatewayRuntime = old })
	source := uploadFixture(t)
	if tc.name == "file" {
		source = filepath.Join(source, "references", "input.txt")
	}
	var out bytes.Buffer
	dest := tc.dest
	if tc.skill {
		dest = ""
	}
	if err := runSandboxUpload(context.Background(), &out, "upload-test", source, dest, tc.skill, tc.noIgnore); err != nil {
		t.Fatal(err)
	}
	want := []string{"sandbox", "upload"}
	if tc.noIgnore {
		want = append(want, "--no-git-ignore")
	}
	want = append(want, "upload-test", source)
	if tc.dest != "" {
		want = append(want, tc.dest)
	}
	got := fake.argsHistory[len(fake.argsHistory)-1]
	if !reflect.DeepEqual(got, managedTaskArgs(want...)) {
		t.Fatalf("got %v want %v", got, managedTaskArgs(want...))
	}
	if tc.dest != "" && tc.name != "file" && !strings.Contains(out.String(), tc.dest+"/test-skill") {
		t.Fatal(out.String())
	}
}

func nativeSkillsProbeFixture(t *testing.T, layout string) (string, string) {
	t.Helper()
	root := t.TempDir()
	pkg := filepath.Join(root, "noca_agent")
	if err := os.MkdirAll(pkg, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "__init__.py"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	expected := filepath.Join(pkg, "skills")
	if layout == "loader-override" {
		expected = filepath.Join(pkg, "custom-skills")
		if err := os.WriteFile(filepath.Join(pkg, "skill_library.py"), []byte("from pathlib import Path\nSKILLS_DIR = Path(__file__).parent / 'custom-skills'\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if layout == "loader-environment" {
		// The bundled constant intentionally differs from the active upload path.
		// This catches probes that ignore the loader's environment override.
		expected = filepath.Join(root, "external-skills")
		t.Setenv("NOCA_SKILLS_DIR", expected)
		loader := "from pathlib import Path\nimport os\nSKILLS_DIR = Path(__file__).parent / 'skills'\ndef skills_directory():\n    return Path(os.environ.get('NOCA_SKILLS_DIR', SKILLS_DIR))\n"
		if err := os.WriteFile(filepath.Join(pkg, "skill_library.py"), []byte(loader), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if layout != "unprepared" {
		if err := os.Mkdir(expected, 0755); err != nil {
			t.Fatal(err)
		}
	}

	return root, expected
}

func testNativeSkillsProbeLayout(t *testing.T, python, layout string) {
	t.Helper()
	root, expected := nativeSkillsProbeFixture(t, layout)
	t.Setenv("PYTHONPATH", root)
	c := exec.Command(python, "-c", nativeSkillsProbe)
	data, err := c.CombinedOutput()
	if layout == "unprepared" {
		if err == nil || !strings.Contains(string(data), "recreate the sandbox") {
			t.Fatalf("error=%v output=%s", err, data)
		}
		return
	}
	if err != nil {
		t.Fatalf("probe failed: %v: %s", err, data)
	}
	expected, err = filepath.EvalSymlinks(expected)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != expected {
		t.Fatalf("got %q want %q", data, expected)
	}
}

func TestReservedCodexSkillRejectedBeforeRuntime(t *testing.T) {
	installTaskSandboxRecord(t, sandbox.Record{ID: "upload-test", Mode: "managed", AgentRuntime: "codex"})
	source := filepath.Join(t.TempDir(), "noca-runtime")
	if err := os.Mkdir(source, 0755); err != nil {
		t.Fatal(err)
	}
	old := resolveGatewayRuntime
	resolveGatewayRuntime = func(io.Writer) (gatewayCommandRunner, error) {
		t.Fatal("reserved skill must be rejected before contacting runtime")
		return nil, errors.New("unexpected runtime resolution")
	}
	t.Cleanup(func() { resolveGatewayRuntime = old })
	var out bytes.Buffer
	err := runSandboxUpload(context.Background(), &out, "upload-test", source, "", true, true)
	if err == nil || !strings.Contains(err.Error(), "reserved") || out.Len() != 0 {
		t.Fatalf("error=%v output=%s", err, &out)
	}
}

func TestUploadDestinationProbe(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	for _, tc := range []struct {
		name, destination, existing string
		directory, blocked          bool
	}{
		{"new file", "new.txt", "", false, false},
		{"existing file", "input.txt", "file", false, true},
		{"default file", "", "file", false, true},
		{"existing directory target", ".", "file", false, true},
		{"directory target without matching child", ".", "", false, true},
		{"trailing slash", "./", "file", false, true},
		{"new bundle", ".", "", true, false},
		{"existing bundle", ".", "directory", true, true},
		{"dangling symlink", "input.txt", "symlink", false, true},
		{"file versus bundle", ".", "file", true, true},
		{"quoted path", "space ' $file.txt", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testUploadDestinationProbe(t, python, tc.destination, tc.existing, tc.directory, tc.blocked)
		})
	}
}

func testUploadDestinationProbe(t *testing.T, python, destination, existing string, directory, blocked bool) {
	t.Helper()
	root := t.TempDir()
	p := filepath.Join(root, "input.txt")
	var err error
	switch existing {
	case "file":
		err = os.WriteFile(p, []byte("original"), 0644)
	case "directory":
		err = os.Mkdir(p, 0755)
	case "symlink":
		err = os.Symlink("missing", p)
	}
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(python, "-I", "-B", "-c", uploadDestinationProbe, "input.txt", destination, fmt.Sprint(directory))
	c.Dir = root
	data, err := c.CombinedOutput()
	if (err != nil) != blocked {
		t.Fatalf("error=%v output=%s", err, data)
	}
	if blocked && !strings.Contains(string(data), "already exists") {
		t.Fatalf("output=%s", data)
	}
	if existing == "file" {
		data, err := os.ReadFile(p)
		if err != nil || string(data) != "original" {
			t.Fatalf("probe changed file: %s %v", data, err)
		}
	}
}

func TestUploadCollisionErrorIsConcise(t *testing.T) {
	fake := &fakeGatewayRuntime{result: openshell.Result{Stderr: "Upload destination already exists: /app/workspace/input.txt\n"}, err: errors.New("verbose command failure")}
	err := checkUploadDestination(context.Background(), fake, "target", "input.txt", "/app/workspace/input.txt", false)
	if err == nil || !strings.Contains(err.Error(), "no files transferred") || strings.Contains(err.Error(), "verbose command") {
		t.Fatalf("error=%v", err)
	}
}

func TestNativeSkillMayUseRuntimeName(t *testing.T) {
	source := filepath.Join(t.TempDir(), "noca-runtime")
	if err := os.Mkdir(source, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "SKILL.md"), []byte("---\nname: noca-runtime\ndescription: Native skill\n---\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := validateUploadTarget(sandbox.Record{AgentRuntime: "native"}, source, true); err != nil {
		t.Fatal(err)
	}
}
