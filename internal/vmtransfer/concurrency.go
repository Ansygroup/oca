// SPDX-License-Identifier: Apache-2.0

package vmtransfer

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/gofrs/flock"
)

// References include waiters so a lock cannot be replaced while anyone uses it.
// Entries are removed when idle, bounding memory by concurrent operations.
type transferLock struct {
	gate chan struct{}
	refs int
}

func (b *Broker) acquire(ctx context.Context, id string) (func(), error) {
	b.locksMu.Lock()
	if b.locks == nil {
		b.locks = make(map[string]*transferLock)
	}
	lock := b.locks[id]
	if lock == nil {
		lock = &transferLock{gate: make(chan struct{}, 1)}
		b.locks[id] = lock
	}
	lock.refs++
	b.locksMu.Unlock()
	releaseRef := func() {
		b.locksMu.Lock()
		defer b.locksMu.Unlock()
		lock.refs--
		if lock.refs == 0 {
			delete(b.locks, id)
		}
	}
	if err := acquireSlot(ctx, lock.gate); err != nil {
		releaseRef()
		return nil, err
	}
	return func() { <-lock.gate; releaseRef() }, nil
}

func acquireSlot(ctx context.Context, gate chan struct{}) error {
	select {
	case gate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-gate
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Bound VM connections independently from per-transfer locking. Local chunks
// and status requests do not wait for these slots. Overlapping remote paths
// serialize (including parent/child and Windows case variants).
const maxRemoteTransfers = 4

func (b *Broker) connect(ctx context.Context, r *Record) (Remote, string, error) {
	relative := r.Request.Destination
	if r.Request.Direction == "download" {
		relative = r.Request.Source
	}
	releasePath, err := b.acquirePath(ctx, strings.ToLower(r.Scope+"/"+relative))
	if err != nil {
		return nil, "", err
	}
	b.remoteOnce.Do(func() { b.remoteSlots = make(chan struct{}, maxRemoteTransfers) })
	if err := acquireSlot(ctx, b.remoteSlots); err != nil {
		releasePath()
		return nil, "", err
	}
	release := func() { <-b.remoteSlots; releasePath() }
	remote, root, err := b.Connect(ctx)
	if err != nil {
		release()
		return nil, "", err
	}
	return &leasedRemote{Remote: remote, release: release}, root, nil
}

type leasedRemote struct {
	Remote
	release func()
}

func (r *leasedRemote) Close() error { defer r.release(); return r.Remote.Close() }

func (b *Broker) acquirePath(ctx context.Context, path string) (func(), error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b.pathsMu.Lock()
		if b.paths == nil {
			b.paths = make(map[string]bool)
			b.pathsChanged = make(chan struct{})
		}
		if !overlappingPath(b.paths, path) {
			b.paths[path] = true
			b.pathsMu.Unlock()
			return func() {
				b.pathsMu.Lock()
				defer b.pathsMu.Unlock()
				delete(b.paths, path)
				close(b.pathsChanged)
				b.pathsChanged = make(chan struct{})
			}, nil
		}
		changed := b.pathsChanged
		b.pathsMu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func overlappingPath(paths map[string]bool, path string) bool {
	for active := range paths {
		if active == path || strings.HasPrefix(active, path+"/") || strings.HasPrefix(path, active+"/") {
			return true
		}
	}
	return false
}

func (b *Broker) publicationLock(id string) *flock.Flock {
	return flock.New(filepath.Join(b.dir(id), "publication.lock"))
}

func (b *Broker) lockPublication(id string) (func(), error) {
	lock := b.publicationLock(id)
	locked, err := lock.TryLock()
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, errors.New("transfer_publication_busy")
	}
	return func() { _ = lock.Unlock() }, nil
}

// The OS releases this lock even if the worker crashes. Unlike an in-memory
// mutex, it also lets a separate CLI process identify a live publication.
func (b *Broker) observePublication(r *Record) error {
	if r.State != "publishing" {
		return nil
	}
	lock := b.publicationLock(r.ID)
	locked, err := lock.TryLock()
	if err != nil || !locked {
		return err
	}
	defer func() { _ = lock.Unlock() }()
	// Publication may have completed between the initial read and acquiring
	// the lock. Read its final atomic record before declaring it interrupted.
	data, err := os.ReadFile(filepath.Join(b.dir(r.ID), "record.json"))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, r); err != nil {
		return err
	}
	if r.State == "publishing" {
		r.State = "unknown"
	}
	return nil
}
