// SPDX-License-Identifier: Apache-2.0
package relayservice

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestLinuxRemovalDisablesBeforeDeletingAndStopsLast(t *testing.T) {
	service := Service{Target: "a", Instance: "instance", Home: t.TempDir()}
	path := filepath.Join(service.Home, "test.service")
	if err := os.WriteFile(path, []byte(service.unit()), 0600); err != nil {
		t.Fatal(err)
	}
	var operations []string
	service.Run = func(_ context.Context, _ string, args ...string) error {
		operation := args[1]
		operations = append(operations, operation)
		_, err := os.Stat(path)
		if (operation == "disable") != (err == nil) {
			t.Fatalf("wrong definition lifetime during %s: %v", operation, err)
		}
		if operation == "stop" && args[2] != "--no-block" {
			t.Fatal("self-removal would wait for itself")
		}
		return nil
	}
	if err := service.removeLinux(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(operations, []string{"disable", "daemon-reload", "stop"}) {
		t.Fatal(operations)
	}
}

func TestLinuxRemovalOfAbsentUnitPreservesUnexpectedErrors(t *testing.T) {
	for _, code := range []string{"5", "1"} {
		t.Run(code, func(t *testing.T) {
			failure := exec.Command("sh", "-c", "exit "+code).Run()
			service := Service{Target: "a", Instance: "instance", Home: t.TempDir()}
			service.Run = func(_ context.Context, _ string, args ...string) error {
				if args[1] == "disable" {
					t.Fatal("disabled nonexistent definition")
				}
				if args[1] == "stop" {
					return failure
				}
				return nil
			}
			err := service.removeLinux(t.Context(), filepath.Join(service.Home, "absent.service"))
			if (err == nil) != (code == "5") {
				t.Fatalf("stop exit %s: %v", code, err)
			}
		})
	}
}

func TestServiceInstallAndRemove(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("user services")
	}
	var calls []string
	service := Service{Home: t.TempDir(), Executable: "/tmp/NOCA Tools/bin", Config: "/tmp/config file", Target: "sandbox", Instance: "instance"}
	service.Run = func(_ context.Context, name string, args ...string) error {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if name == "launchctl" && args[0] == "print" {
			return errors.New("not loaded")
		}
		return nil
	}
	if err := service.Ensure(t.Context()); err != nil {
		t.Fatal(err)
	}
	path, err := service.path()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "relay-worker") {
		t.Fatal(string(data))
	}
	if err := service.Remove(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(calls) < 2 {
		t.Fatal(calls)
	}
}
func TestRelayLabelAndLogPath(t *testing.T) {
	service := Service{Home: t.TempDir(), Target: "sandbox", Instance: "instance"}
	if !strings.HasPrefix(service.Label(), "com.nvidia.noca.relay.") {
		t.Fatalf("unexpected relay label %q", service.Label())
	}
	if want := filepath.Join(service.Home, ".noca", "relay", service.Label()+".log"); service.logPath() != want {
		t.Fatalf("log path = %q, want %q", service.logPath(), want)
	}
}

func TestServiceArgumentEscaping(t *testing.T) {
	service := Service{Executable: "/tmp/a & b", Target: "x<&", Instance: "i", Config: "/tmp/a % $ b"}
	var decoded any
	if err := xml.Unmarshal([]byte(service.plist()), &decoded); err != nil {
		t.Fatal(err)
	}
	unit := service.unit()
	if !strings.Contains(unit, `"/tmp/a & b"`) || !strings.Contains(unit, "%% $$") {
		t.Fatal(unit)
	}
	other := service
	other.Instance = "new"
	if service.Label() == other.Label() {
		t.Fatal("instance not bound")
	}
}

func TestChangedExecutableRestartsManagedService(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("user services")
	}
	var calls []string
	service := Service{Home: t.TempDir(), Executable: "/bin/old", Target: "sandbox", Instance: "instance"}
	service.Run = func(_ context.Context, name string, args ...string) error {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return nil
	}
	if err := service.Ensure(t.Context()); err != nil {
		t.Fatal(err)
	}
	calls = nil
	service.Executable = "/bin/new"
	if err := service.Ensure(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := "restart"
	if runtime.GOOS == "darwin" {
		want = "bootout"
	}
	if !strings.Contains(strings.Join(calls, "\n"), want) {
		t.Fatal(calls)
	}
}

func TestExplicitRestartTargetsOnlyOneService(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("user services")
	}
	var calls []string
	a := Service{Home: t.TempDir(), Executable: "/bin/noca", Target: "a", Instance: "instance-a"}
	a.Run = func(_ context.Context, name string, args ...string) error {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return nil
	}
	b := a
	b.Target, b.Instance = "b", "instance-b"
	for _, service := range []Service{a, b} {
		if err := service.Ensure(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	calls = nil
	if err := a.Restart(t.Context()); err != nil {
		t.Fatal(err)
	}
	output := strings.Join(calls, "\n")
	if strings.Contains(output, b.Label()) {
		t.Fatalf("A's restart touched B: %s", output)
	}
	want := "restart " + a.Label() + ".service"
	if runtime.GOOS == "darwin" {
		want = "kickstart -k gui/" + fmt.Sprint(os.Getuid()) + "/" + a.Label()
	}
	if !strings.Contains(output, want) {
		t.Fatalf("unchanged service was not restarted: %s", output)
	}
	if runtime.GOOS == "darwin" && strings.Contains(output, "bootout") {
		t.Fatalf("explicit restart unloaded the service: %s", output)
	}
}

func TestBootstrapRetriesAsynchronousBootout(t *testing.T) {
	attempts := 0
	service := Service{Target: "sandbox", Instance: "instance"}
	service.Run = func(_ context.Context, _ string, args ...string) error {
		if args[0] == "bootstrap" {
			attempts++
			if attempts == 2 {
				return nil
			}
		}
		return errors.New("job still unloading")
	}
	if err := service.bootstrap(t.Context(), "gui/501", "test.plist"); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 {
		t.Fatal(attempts)
	}
}
