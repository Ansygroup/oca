// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/term"

	"ansy/oca/internal/vm"
)

var isVMCreateTTY = func(w io.Writer) bool {
	file, ok := w.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

type vmCreateReporter struct {
	errOut  io.Writer
	verbose bool
	tty     bool

	mu          sync.Mutex
	activeBar   bool
	lastBarLine int
}

func newVMCreateReporter(cmd interface {
	ErrOrStderr() io.Writer
}) *vmCreateReporter {
	errWriter := cmd.ErrOrStderr()
	return &vmCreateReporter{
		errOut:  errWriter,
		verbose: verbose,
		tty:     isVMCreateTTY(errWriter),
	}
}

func (r *vmCreateReporter) Handle(event vm.CreateProgressEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()

	switch event.Kind {
	case vm.CreateProgressMilestone, vm.CreateProgressStart:
		r.finishBarLocked()
		_, _ = fmt.Fprintf(r.errOut, "[%s] %s\n", createProgressLabel(event.Stage), capitalizeProgressMessage(event.Message))
	case vm.CreateProgressDetail:
		if r.verbose || event.Stage == vm.CreateProgressStageDeployServices {
			message := "  - " + event.Message
			if progress, ok := parseByteProgressMessage(message); ok && r.tty {
				r.renderBarLocked(progress)
				return
			}
			r.finishBarLocked()
			_, _ = fmt.Fprintln(r.errOut, message)
		}
	case vm.CreateProgressFinish:
		r.finishBarLocked()
		_, _ = fmt.Fprintf(r.errOut, "[OK] %s\n", capitalizeProgressMessage(event.Message))
	case vm.CreateProgressStatistic:
		r.finishBarLocked()
		_, _ = fmt.Fprintf(r.errOut, "[PERF] %s\n", capitalizeProgressMessage(event.Message))
	}
}

func (r *vmCreateReporter) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finishBarLocked()
}

func (r *vmCreateReporter) renderBarLocked(progress byteProgressMessage) {
	renderProgressBar(r.errOut, progress, &r.activeBar, &r.lastBarLine)
}

func (r *vmCreateReporter) finishBarLocked() {
	finishProgressBar(r.errOut, &r.activeBar, &r.lastBarLine)
}

func createProgressLabel(stage vm.CreateProgressStage) string {
	switch stage {
	case vm.CreateProgressStageCheckMultipass:
		return "CHECK"
	case vm.CreateProgressStagePrepareCloudInit, vm.CreateProgressStageLaunchVM, vm.CreateProgressStageProvisionGuest:
		return "BASE"
	case vm.CreateProgressStageCloneVM:
		return "CLONE"
	case vm.CreateProgressStageDiscoverIP, vm.CreateProgressStageValidateSSH:
		return "CONNECT"
	case vm.CreateProgressStageDeployServices:
		return "SERVICES"
	case vm.CreateProgressStageSaveRegistry:
		return "SAVE"
	case vm.CreateProgressStageCleanupVM:
		return "CLEANUP"
	default:
		return "CREATE"
	}
}

func capitalizeProgressMessage(message string) string {
	if message == "" {
		return message
	}
	first := message[0]
	if first >= 'a' && first <= 'z' {
		return string(first-'a'+'A') + message[1:]
	}
	return message
}

type vmAddReporter struct {
	errOut io.Writer
	tty    bool

	mu          sync.Mutex
	activeBar   bool
	lastBarLine int
}

type byteProgressMessage struct {
	prefix  string
	label   string
	current string
	total   string
	percent int
}

func newVMAddReporter(cmd interface {
	ErrOrStderr() io.Writer
}) *vmAddReporter {
	errWriter := cmd.ErrOrStderr()
	return &vmAddReporter{
		errOut: errWriter,
		tty:    isVMCreateTTY(errWriter),
	}
}

func (r *vmAddReporter) Handle(message string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if progress, ok := parseByteProgressMessage(message); ok && r.tty {
		r.renderBarLocked(progress)
		return
	}

	r.finishBarLocked()
	_, _ = fmt.Fprintln(r.errOut, message)
}

func (r *vmAddReporter) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finishBarLocked()
}

func (r *vmAddReporter) renderBarLocked(progress byteProgressMessage) {
	renderProgressBar(r.errOut, progress, &r.activeBar, &r.lastBarLine)
}

func (r *vmAddReporter) finishBarLocked() {
	finishProgressBar(r.errOut, &r.activeBar, &r.lastBarLine)
}

func renderProgressBar(out io.Writer, progress byteProgressMessage, activeBar *bool, lastBarLine *int) {
	const width = 30
	percent := progress.percent
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	filled := percent * width / 100
	bar := strings.Repeat("#", filled) + strings.Repeat("-", width-filled)
	line := fmt.Sprintf("%s%s [%s] %s / %s %d%%", progress.prefix, progress.label, bar, progress.current, progress.total, percent)
	padding := ""
	if *lastBarLine > len(line) {
		padding = strings.Repeat(" ", *lastBarLine-len(line))
	}
	_, _ = fmt.Fprintf(out, "\r%s%s", line, padding)
	*lastBarLine = len(line)
	*activeBar = percent < 100
	if percent >= 100 {
		_, _ = fmt.Fprint(out, "\n")
		*lastBarLine = 0
	}
}

func finishProgressBar(out io.Writer, activeBar *bool, lastBarLine *int) {
	if !*activeBar {
		return
	}
	_, _ = fmt.Fprint(out, "\n")
	*activeBar = false
	*lastBarLine = 0
}

func parseByteProgressMessage(message string) (byteProgressMessage, bool) {
	trimmed := strings.TrimSpace(message)
	if trimmed == "" {
		return byteProgressMessage{}, false
	}
	prefix := ""
	content := message
	if strings.HasPrefix(content, "  - ") {
		prefix = "  - "
		content = strings.TrimPrefix(content, "  - ")
	}

	openParen := strings.LastIndex(content, " (")
	if openParen < 0 || !strings.HasSuffix(content, "%)") {
		return byteProgressMessage{}, false
	}
	percentText := strings.TrimSuffix(strings.TrimPrefix(content[openParen:], " ("), "%)")
	percent, err := strconv.Atoi(percentText)
	if err != nil {
		return byteProgressMessage{}, false
	}
	beforePercent := content[:openParen]
	labelSep := strings.LastIndex(beforePercent, ": ")
	if labelSep < 0 {
		return byteProgressMessage{}, false
	}
	label := beforePercent[:labelSep]
	amounts := beforePercent[labelSep+2:]
	amountSep := strings.Index(amounts, " / ")
	if amountSep < 0 {
		return byteProgressMessage{}, false
	}
	current := strings.TrimSpace(amounts[:amountSep])
	total := strings.TrimSpace(amounts[amountSep+3:])
	if label == "" || current == "" || total == "" {
		return byteProgressMessage{}, false
	}
	return byteProgressMessage{
		prefix:  prefix,
		label:   label,
		current: current,
		total:   total,
		percent: percent,
	}, true
}
