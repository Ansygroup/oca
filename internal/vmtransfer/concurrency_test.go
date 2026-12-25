// SPDX-License-Identifier: Apache-2.0

package vmtransfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"
)

func TestQueuedTransferHonorsCancellation(t *testing.T) {
	b := &Broker{}
	release, err := b.acquire(t.Context(), ID("scope", "call"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := b.Handle(ctx, "scope", "target", "task", "status", ID("scope", "call"), Request{}, nil, 0, 0, "")
		done <- err
	}()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled transfer is still waiting for another transfer")
	}
}

type blockedPublicationRemote struct {
	*localRemote
	started chan struct{}
	release chan struct{}
}

func (r *blockedPublicationRemote) Create(p string) (io.WriteCloser, error) {
	close(r.started)
	<-r.release
	return r.localRemote.Create(p)
}

func TestInspectionDistinguishesLivePublication(t *testing.T) {
	b, remote, root := fixture(t)
	blocked := &blockedPublicationRemote{remote, make(chan struct{}), make(chan struct{})}
	b.Connect = func(context.Context) (Remote, string, error) { return blocked, root, nil }
	done := make(chan error, 1)
	go func() {
		_, err := upload(t, b, ID("scope", "live"), "file.txt", "hello", false)
		done <- err
	}()
	<-blocked.started
	// A separate Broker models the transfer-status CLI, with no shared mutex.
	observer := &Broker{Directory: b.Directory}
	assertListedState(t, observer, "publishing")
	close(blocked.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	assertListedState(t, observer, "completed")
}

func TestInspectionRecognizesInterruptedPublication(t *testing.T) {
	b, remote, _ := fixture(t)
	remote.failRename = true
	if _, err := upload(t, b, ID("scope", "interrupted"), "file.txt", "hello", false); err == nil {
		t.Fatal("expected publication failure")
	}
	assertListedState(t, &Broker{Directory: b.Directory}, "unknown")
}

func assertListedState(t *testing.T, b *Broker, want string) {
	t.Helper()
	records, err := b.List("sandbox", "task")
	if err != nil || len(records) != 1 {
		t.Errorf("records=%v error=%v", records, err)
		return
	}
	if records[0].State != want {
		t.Errorf("state=%s, want %s", records[0].State, want)
	}
}

// Both publications must enter remote writes before either is released. This
// fails with the old broker-wide gate, independent of machine timing/speed.
type parallelPublicationRemote struct {
	*localRemote
	started chan string
	release chan struct{}
}

func (r *parallelPublicationRemote) Create(p string) (io.WriteCloser, error) {
	r.started <- p
	<-r.release
	return r.localRemote.Create(p)
}

func TestUnrelatedPublicationsOverlap(t *testing.T) {
	b, remote, root := fixture(t)
	probe := &parallelPublicationRemote{remote, make(chan string, 2), make(chan struct{})}
	b.Connect = func(context.Context) (Remote, string, error) { return probe, root, nil }
	ids := []string{ID("scope", "parallel-a"), ID("scope", "parallel-b")}
	for i, id := range ids {
		stageUpload(t, b, id, fmt.Sprintf("shared/file-%d.txt", i), "parallel content")
	}
	done := make(chan error, 2)
	for _, id := range ids {
		go func() { _, err := call(t, b, "finish", id, Request{}, nil, 0, 0, ""); done <- err }()
	}
	// Always release blocked workers, including when an assertion fails.
	defer func() {
		close(probe.release)
		for range ids {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
	}()
	for range ids {
		select {
		case <-probe.started:
		case <-time.After(5 * time.Second):
			t.Fatal("unrelated publications did not run concurrently")
		}
	}
	// Chunks/status for another transfer remain usable while both are publishing.
	other := ID("scope", "local")
	stageUpload(t, b, other, "third.txt", "local content")
	if _, err := call(t, b, "status", other, Request{}, nil, 0, 0, ""); err != nil {
		t.Fatal(err)
	}
}

func stageUpload(t *testing.T, b *Broker, id, dest, data string) {
	t.Helper()
	if _, err := call(t, b, "begin", id, Request{Direction: "upload", Source: "/tmp/input", Destination: dest}, []Entry{entry(".", data)}, 0, 0, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, b, "chunk", id, Request{}, nil, 0, 0, data); err != nil {
		t.Fatal(err)
	}
}

func TestTransferResumeUsesOriginalLock(t *testing.T) {
	b, _, _ := fixture(t)
	id := ID("scope", "original")
	release, err := b.acquire(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = b.Handle(ctx, "scope", "sandbox", "task", "begin", ID("scope", "new-call"), Request{Direction: "upload", Source: "/tmp/input", Destination: "out", TransferID: id}, nil, 0, 0, "")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("resume escaped original transfer lock: %v", err)
	}
}

func TestRemoteLimitAndOverlappingPaths(t *testing.T) {
	b, _, _ := fixture(t)
	var remotes []Remote
	for i := 0; i < maxRemoteTransfers; i++ {
		remote, _, err := b.connect(t.Context(), &Record{Scope: "scope", Request: Request{Direction: "upload", Destination: fmt.Sprintf("file-%d", i)}})
		if err != nil {
			t.Fatal(err)
		}
		remotes = append(remotes, remote)
	}
	for _, dest := range []string{"different", "FILE-0", "file-0/child"} {
		t.Run(dest, func(t *testing.T) { assertRemoteWaits(t, b, dest) })
	}
	for _, remote := range remotes {
		if err := remote.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if len(b.paths) != 0 {
		t.Fatal("path reservations leaked")
	}
	remote, _, err := b.connect(t.Context(), &Record{Scope: "scope", Request: Request{Direction: "download", Source: "file-0"}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = remote.Close() }()
	// Capacity is available now: these requests wait because paths overlap.
	for _, dest := range []string{"FILE-0", "file-0/child"} {
		assertRemoteWaits(t, b, dest)
	}
}
func assertRemoteWaits(t *testing.T, b *Broker, dest string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	remote, _, err := b.connect(ctx, &Record{Scope: "scope", Request: Request{Direction: "upload", Destination: dest}})
	if remote != nil {
		_ = remote.Close()
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("remote should wait: %v", err)
	}
}

func TestConcurrentUploadsCannotReplaceSameDestination(t *testing.T) {
	b, _, _ := fixture(t)
	ids := []string{ID("scope", "same-a"), ID("scope", "same-b")}
	for i, id := range ids {
		stageUpload(t, b, id, "same.txt", fmt.Sprint(i))
	}
	done := make(chan error, 2)
	for _, id := range ids {
		go func() { _, err := call(t, b, "finish", id, Request{}, nil, 0, 0, ""); done <- err }()
	}
	successes := 0
	for range ids {
		err := <-done
		if err == nil {
			successes++
			continue
		}
		if err.Error() != "transfer_destination_exists" {
			t.Fatal(err)
		}
	}
	if successes != 1 {
		t.Fatalf("expected one publication, got %d", successes)
	}
	if len(b.locks) != 0 || len(b.paths) != 0 {
		t.Fatal("completed operations retained locks")
	}
}
