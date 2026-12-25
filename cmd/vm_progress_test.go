// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"strings"
	"testing"

	"ansy/oca/internal/vm"
)

func TestVMCreateReporterVerboseDetailPrintsStepAndDetailLines(t *testing.T) {
	var errOut bytes.Buffer
	reporter := &vmCreateReporter{
		errOut:  &errOut,
		verbose: true,
	}

	startMessage := "create failed; cleaning up Multipass VM vm-alpha"
	detailMessage := "failed to clean up Multipass VM vm-alpha: delete failed"

	reporter.Handle(vm.CreateProgressEvent{
		Kind:    vm.CreateProgressStart,
		Stage:   vm.CreateProgressStageCleanupVM,
		Message: startMessage,
	})
	reporter.Handle(vm.CreateProgressEvent{
		Kind:    vm.CreateProgressDetail,
		Stage:   vm.CreateProgressStageCleanupVM,
		Message: detailMessage,
	})
	reporter.Close()

	got := errOut.String()
	for _, want := range []string{"[CLEANUP] Create failed; cleaning up Multipass VM vm-alpha\n", "  - " + detailMessage + "\n"} {
		if !strings.Contains(got, want) {
			t.Fatalf("stderr = %q, want %q", got, want)
		}
	}
	if strings.Contains(got, "\r") {
		t.Fatalf("stderr = %q, want no carriage-return spinner output", got)
	}
}

func TestVMCreateReporterCloseDoesNotEmitSpinnerControl(t *testing.T) {
	var errOut bytes.Buffer
	reporter := &vmCreateReporter{
		errOut:  &errOut,
		verbose: false,
	}

	reporter.Handle(vm.CreateProgressEvent{
		Kind:    vm.CreateProgressStart,
		Stage:   vm.CreateProgressStageLaunchVM,
		Message: "launching Multipass VM vm-alpha",
	})
	reporter.Close()

	got := errOut.String()
	if got != "[BASE] Launching Multipass VM vm-alpha\n" {
		t.Fatalf("stderr = %q, want labeled progress line", got)
	}
}

func TestCreateProgressLabelsCoverConditionalBaseCloneFlow(t *testing.T) {
	tests := []struct {
		stage vm.CreateProgressStage
		want  string
	}{
		{vm.CreateProgressStageCheckMultipass, "CHECK"},
		{vm.CreateProgressStagePrepareCloudInit, "BASE"},
		{vm.CreateProgressStageLaunchVM, "BASE"},
		{vm.CreateProgressStageProvisionGuest, "BASE"},
		{vm.CreateProgressStageCloneVM, "CLONE"},
		{vm.CreateProgressStageDiscoverIP, "CONNECT"},
		{vm.CreateProgressStageValidateSSH, "CONNECT"},
		{vm.CreateProgressStageDeployServices, "SERVICES"},
		{vm.CreateProgressStageSaveRegistry, "SAVE"},
		{vm.CreateProgressStageCleanupVM, "CLEANUP"},
	}

	for _, test := range tests {
		if got := createProgressLabel(test.stage); got != test.want {
			t.Errorf("createProgressLabel(%q) = %q, want %q", test.stage, got, test.want)
		}
	}
}

func TestVMCreateReporterPrintsPerformanceStatistics(t *testing.T) {
	var errOut bytes.Buffer
	reporter := &vmCreateReporter{errOut: &errOut}

	for _, message := range []string{
		"base VM creation: 12m3.4s",
		"clone VM: 1.2s",
		"start cloned VM: 14.8s",
	} {
		reporter.Handle(vm.CreateProgressEvent{
			Kind:    vm.CreateProgressStatistic,
			Stage:   vm.CreateProgressStageCloneVM,
			Message: message,
		})
	}

	got := errOut.String()
	for _, want := range []string{
		"[PERF] Base VM creation: 12m3.4s\n",
		"[PERF] Clone VM: 1.2s\n",
		"[PERF] Start cloned VM: 14.8s\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("stderr = %q, want %q", got, want)
		}
	}
}

func TestVMAddReporterRendersByteProgressAsTTYProgressBar(t *testing.T) {
	var errOut bytes.Buffer
	reporter := &vmAddReporter{
		errOut: &errOut,
		tty:    true,
	}

	reporter.Handle("  - Uploaded NOCA services archive: 5.0 MiB / 266.6 MiB (2%)")
	reporter.Handle("  - Uploaded NOCA services archive: 266.6 MiB / 266.6 MiB (100%)")

	got := errOut.String()
	if strings.Contains(got, "(2%)\n") {
		t.Fatalf("stderr = %q, want in-place progress bar instead of line per update", got)
	}
	if strings.Count(got, "\n") != 1 {
		t.Fatalf("stderr = %q, want one finalized progress line", got)
	}
	for _, want := range []string{
		"\r  - Uploaded NOCA services archive [",
		"266.6 MiB / 266.6 MiB 100%",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("stderr = %q, want %q", got, want)
		}
	}
}

func TestVMAddReporterFlushesProgressBarBeforeNormalMessage(t *testing.T) {
	var errOut bytes.Buffer
	reporter := &vmAddReporter{
		errOut: &errOut,
		tty:    true,
	}

	reporter.Handle("  - Uploaded NOCA services archive: 5.0 MiB / 266.6 MiB (2%)")
	reporter.Handle("  - Extracting NOCA services archive in C:/Temp/noca-services/0.0.60")

	got := errOut.String()
	if !strings.Contains(got, "\n  - Extracting NOCA services archive") {
		t.Fatalf("stderr = %q, want normal message on a new line", got)
	}
}
