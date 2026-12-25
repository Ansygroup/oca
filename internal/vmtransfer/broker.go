// SPDX-License-Identifier: Apache-2.0

package vmtransfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

type Request struct {
	Direction   string `json:"direction"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Overwrite   bool   `json:"overwrite"`
	TransferID  string `json:"transfer_id"`
}
type Record struct {
	ID          string  `json:"transfer_id"`
	Scope       string  `json:"scope"`
	Target      string  `json:"target"`
	Task        string  `json:"task"`
	Binding     string  `json:"binding"`
	Request     Request `json:"request"`
	Entries     []Entry `json:"entries"`
	State       string  `json:"state"`
	Destination string  `json:"destination"`
	Backup      string  `json:"backup,omitempty"`
	Updated     int64   `json:"updated"`
}

// Connect must revalidate the sandbox's linked VM before returning credentials.
type Broker struct {
	Directory    string
	Binding      string
	Instance     string
	Connect      func(context.Context) (Remote, string, error)
	Validate     func() error
	locksMu      sync.Mutex
	locks        map[string]*transferLock
	remoteOnce   sync.Once
	remoteSlots  chan struct{}
	pathsMu      sync.Mutex
	paths        map[string]bool
	pathsChanged chan struct{}
}

func ID(scope, call string) string {
	h := sha256.Sum256([]byte(scope + "\x00" + call))
	return hex.EncodeToString(h[:])
}
func validID(id string) bool {
	b, e := hex.DecodeString(id)
	return e == nil && len(b) == 32 && hex.EncodeToString(b) == id
}
func (b *Broker) dir(id string) string { return filepath.Join(b.Directory, id) }
func (b *Broker) save(r *Record) error {
	r.Updated = time.Now().Unix()
	data, e := json.Marshal(r)
	if e != nil {
		return e
	}
	p := filepath.Join(b.dir(r.ID), "record.json")
	f, e := os.CreateTemp(b.dir(r.ID), "record-*")
	if e != nil {
		return e
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, e = f.Write(data); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), p)
}
func (b *Broker) load(scope, id string) (*Record, error) {
	if !validID(id) {
		return nil, errors.New("transfer_id_invalid")
	}
	data, e := os.ReadFile(filepath.Join(b.dir(id), "record.json"))
	if e != nil {
		return nil, errors.New("transfer_not_found")
	}
	var r Record
	if json.Unmarshal(data, &r) != nil || r.Scope != scope || r.Binding != b.Binding {
		return nil, errors.New("transfer_access_denied")
	}
	return &r, nil
}
func result(r *Record) map[string]any {
	return map[string]any{"transfer_id": r.ID, "state": r.State, "destination": r.Destination, "entries": r.Entries, "backup": r.Backup}
}

// Handle is called only after signed scope and per-tool authorization checks.
// Operations on the same transfer serialize; unrelated transfers run concurrently.
func (b *Broker) Handle(ctx context.Context, scope, target, task, method, id string, args Request, entries []Entry, index int, offset int64, data string, authorize ...func() error) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	lockID := id
	if method == "begin" && args.TransferID != "" {
		lockID = args.TransferID
	}
	if !validID(lockID) {
		return nil, errors.New("transfer_id_invalid")
	}
	release, err := b.acquire(ctx, lockID)
	if err != nil {
		return nil, err
	}
	defer release()
	if b.Validate != nil {
		if err := b.Validate(); err != nil {
			return nil, err
		}
		authorize = append(authorize, b.Validate)
	}
	if method == "begin" {
		return b.begin(ctx, scope, target, task, id, args, entries)
	}
	r, e := b.load(scope, id)
	if e != nil {
		return nil, e
	}
	return b.handleRecord(ctx, r, method, index, offset, data, authorize...)
}

func (b *Broker) handleRecord(ctx context.Context, r *Record, method string, index int, offset int64, data string, authorize ...func() error) (map[string]any, error) {
	switch method {
	case "status":
		if err := b.observePublication(r); err != nil {
			return nil, err
		}
		return result(r), nil
	case "cancel":
		if r.State == "publishing" || r.State == "unknown" || r.State == "completed" {
			return nil, errors.New("transfer_cannot_cancel")
		}
		r.State = "cancelled"
		if e := b.save(r); e != nil {
			return nil, e
		}
		for i := range r.Entries {
			_ = os.Remove(filepath.Join(b.dir(r.ID), strconv.Itoa(i)))
		}
		return result(r), nil
	case "chunk":
		return b.chunk(r, index, offset, data)
	case "read":
		return b.read(r, index, offset)
	case "finish":
		return b.finish(ctx, r, authorize...)
	default:
		return nil, errors.New("transfer_method_invalid")
	}
}

func (b *Broker) begin(ctx context.Context, scope, target, task, id string, args Request, entries []Entry) (map[string]any, error) {
	if !validID(id) || !validRequest(args) {
		return nil, errors.New("transfer_arguments_invalid")
	}
	if args.TransferID != "" {
		id = args.TransferID
	}
	if !validID(id) {
		return nil, errors.New("transfer_id_invalid")
	}
	// Resume binds to the same request, with only its explicit resume ID omitted.
	args.TransferID = ""
	if old, e := b.resume(scope, id, args); old != nil || e != nil {
		return old, e
	}

	if args.Direction == "upload" {
		if e := Validate(entries); e != nil {
			return nil, e
		}
	}
	if e := b.createTransferDirectory(id); e != nil {
		return nil, e
	}
	r := &Record{ID: id, Scope: scope, Target: target, Task: task, Binding: b.Binding, Request: args, Entries: entries, State: "receiving"}
	if args.Direction == "download" {
		if e := b.prepareDownload(ctx, r); e != nil {
			return nil, e
		}
	}

	if e := b.save(r); e != nil {
		return nil, e
	}
	return result(r), nil
}

func (b *Broker) chunk(r *Record, index int, offset int64, encoded string) (map[string]any, error) {
	if r.State != "receiving" || r.Request.Direction != "upload" || index < 0 || index >= len(r.Entries) || r.Entries[index].Directory || offset < 0 || len(encoded) > base64.StdEncoding.EncodedLen(ChunkSize) {
		return nil, errors.New("transfer_chunk_invalid")
	}
	data, e := base64.StdEncoding.Strict().DecodeString(encoded)
	if e != nil || len(data) > ChunkSize || offset > r.Entries[index].Size-int64(len(data)) {
		return nil, errors.New("transfer_chunk_invalid")
	}
	f, e := os.OpenFile(filepath.Join(b.dir(r.ID), strconv.Itoa(index)), os.O_CREATE|os.O_RDWR, 0o600)
	if e != nil {
		return nil, e
	}
	defer func() { _ = f.Close() }()
	if e := writeChunk(f, offset, data); e != nil {
		return nil, e
	}

	return map[string]any{"offset": offset + int64(len(data))}, nil
}
func (b *Broker) read(r *Record, index int, offset int64) (map[string]any, error) {
	if r.State != "ready" || r.Request.Direction != "download" || index < 0 || index >= len(r.Entries) || r.Entries[index].Directory || offset < 0 || offset > r.Entries[index].Size {
		return nil, errors.New("transfer_chunk_invalid")
	}
	f, e := os.Open(filepath.Join(b.dir(r.ID), strconv.Itoa(index)))
	if e != nil {
		return nil, e
	}
	defer func() { _ = f.Close() }()
	data := make([]byte, ChunkSize)
	n, e := f.ReadAt(data, offset)
	if e != nil && e != io.EOF {
		return nil, e
	}
	return map[string]any{"data": base64.StdEncoding.EncodeToString(data[:n]), "offset": offset + int64(n)}, nil
}
func (b *Broker) verify(r *Record) error {
	for i, entry := range r.Entries {
		if entry.Directory {
			continue
		}
		f, e := os.OpenFile(filepath.Join(b.dir(r.ID), strconv.Itoa(i)), os.O_CREATE|os.O_RDONLY, 0o600)
		if e != nil {
			return e
		}
		hash, n, e := Hash(f)
		_ = f.Close()
		if e != nil || hash != entry.SHA256 || n != entry.Size {
			return errors.New("transfer_checksum_mismatch")
		}
	}
	return nil
}
func (b *Broker) finish(ctx context.Context, r *Record, authorize ...func() error) (map[string]any, error) {
	if r.State == "completed" {
		return result(r), nil
	}
	if r.Request.Direction == "download" && r.State == "ready" {
		r.State = "completed"
		return result(r), b.save(r)
	}
	if r.State != "receiving" {
		return nil, errors.New("transfer_outcome_unknown")
	}
	unlock, err := b.lockPublication(r.ID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if e := b.verify(r); e != nil {
		return nil, e
	}
	remote, root, e := b.connect(ctx, r)
	if e != nil {
		return nil, e
	}
	defer func() { _ = remote.Close() }()
	taskRoot, dest, exists, e := publicationDestination(remote, root, r)
	if e != nil {
		return nil, e
	}

	// Persist uncertainty BEFORE any remote write. A lost process never republishes.
	r.State = "publishing"
	r.Destination = dest
	if e = b.save(r); e != nil {
		return nil, e
	}
	stage := path.Join(taskRoot, ".stage-"+r.ID)
	for i, entry := range r.Entries {
		if e := b.stageEntry(ctx, remote, stage, r, i, entry); e != nil {
			return nil, e
		}
	}

	if e = verifyPublication(ctx, remote, stage, r, authorize); e != nil {
		return nil, e
	}

	if e = b.publish(remote, taskRoot, stage, dest, exists, r); e != nil {
		return nil, e
	}

	r.State = "completed"
	if e = b.save(r); e != nil {
		return nil, e
	}
	return result(r), nil
}

func (b *Broker) List(target, task string) ([]Record, error) {
	items, e := os.ReadDir(b.Directory)
	if errors.Is(e, fs.ErrNotExist) {
		return []Record{}, nil
	}
	if e != nil {
		return nil, e
	}
	out := []Record{}
	for _, item := range items {
		if !item.IsDir() || !validID(item.Name()) {
			continue
		}
		data, e := os.ReadFile(filepath.Join(b.dir(item.Name()), "record.json"))
		var r Record
		if e == nil && json.Unmarshal(data, &r) == nil && r.Target == target && (task == "" || r.Task == task) {
			if err := b.observePublication(&r); err != nil {
				return nil, err
			}
			out = append(out, r)
		}
	}
	return out, nil
}

func SafeError(err error) error {
	if err == nil {
		return nil
	}
	s := err.Error()
	if len(s) < 80 && len(s) > 9 && s[:9] == "transfer_" {
		return errors.New(s)
	}
	return fmt.Errorf("transfer_io_error")
}

func (b *Broker) prepareDownload(ctx context.Context, r *Record) error {
	r.State = "preparing"
	if e := b.save(r); e != nil {
		return e
	}
	remote, root, e := b.connect(ctx, r)
	if e != nil {
		return e
	}
	defer func() { _ = remote.Close() }()
	taskRoot, e := checked(remote, root, r.Scope, false)
	if e != nil {
		return errors.New("transfer_source_unavailable")
	}
	if _, e = checked(remote, taskRoot, path.Dir(r.Request.Source), false); path.Dir(r.Request.Source) != "." && e != nil {
		return errors.New("transfer_path_unsafe")
	}
	source := path.Join(taskRoot, r.Request.Source)
	r.Entries, e = remoteManifest(remote, source)
	if e != nil {
		return errors.New("transfer_source_invalid")
	}
	for i, entry := range r.Entries {
		if e := b.downloadFile(remote, source, r, i, entry); e != nil {
			return e
		}
	}

	if e = b.verify(r); e != nil {
		return e
	}
	r.State = "ready"
	r.Destination = r.Request.Destination
	return nil
}

func (b *Broker) downloadFile(remote Remote, source string, r *Record, i int, entry Entry) error {
	if entry.Directory {
		return nil
	}
	src, e := remote.Open(path.Join(source, entry.Path))
	if e != nil {
		return errors.New("transfer_read_failed")
	}
	dst, e := os.OpenFile(filepath.Join(b.dir(r.ID), strconv.Itoa(i)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if e != nil {
		_ = src.Close()
		return e
	}
	_, e = io.Copy(dst, io.LimitReader(src, entry.Size+1))
	_ = src.Close()
	e = errors.Join(e, dst.Close())
	if e != nil {
		return errors.New("transfer_read_failed")
	}
	return nil
}

func (b *Broker) resume(scope, id string, args Request) (map[string]any, error) {
	if old, e := b.load(scope, id); e == nil {
		if old.Request != args {
			return nil, errors.New("transfer_arguments_changed")
		}
		if old.State == "publishing" {
			if e = b.observePublication(old); e != nil {
				return nil, e
			}
		}
		return result(old), nil
	} else if !errors.Is(e, fs.ErrNotExist) {
		if _, se := os.Stat(b.dir(id)); !errors.Is(se, fs.ErrNotExist) {
			return nil, e
		}
	}
	return nil, nil
}

func (b *Broker) stageEntry(ctx context.Context, remote Remote, stage string, r *Record, i int, entry Entry) error {
	var e error

	if ctx.Err() != nil {
		return errors.New("transfer_interrupted")
	}
	p := path.Join(stage, entry.Path)
	if entry.Directory {
		e = remote.Mkdir(p)
	} else {
		var dst io.WriteCloser
		dst, e = remote.Create(p)
		if e == nil {
			src, se := os.Open(filepath.Join(b.dir(r.ID), strconv.Itoa(i)))
			if se != nil {
				_ = dst.Close()
				return se
			}
			_, e = io.Copy(dst, src)
			_ = src.Close()
			ce := dst.Close()
			if e == nil {
				e = ce
			}
		}
	}
	if e != nil {
		return errors.New("transfer_publish_interrupted")
	}
	return nil
}

func verifyPublication(ctx context.Context, remote Remote, stage string, r *Record, authorize []func() error) error {
	actual, e := remoteManifest(remote, stage)
	if e != nil {
		return errors.New("transfer_verify_failed")
	}
	a, _ := json.Marshal(actual)
	want, _ := json.Marshal(r.Entries)
	if !bytes.Equal(a, want) {
		return errors.New("transfer_verify_failed")
	}
	// Recheck the live task immediately before publication after streaming.
	for _, check := range authorize {
		if e = check(); e != nil {
			return errors.New("transfer_authorization_expired")
		}
	}
	if e = ctx.Err(); e != nil {
		return errors.New("transfer_interrupted")
	}
	return nil
}

func writeChunk(f *os.File, offset int64, data []byte) error {
	info, e := f.Stat()
	if e != nil {
		return e
	}
	if offset < info.Size() {
		old := make([]byte, len(data))
		n, e := f.ReadAt(old, offset)
		if e != nil || n != len(data) || !bytes.Equal(old, data) {
			return errors.New("transfer_chunk_conflict")
		}
	} else if offset == info.Size() {
		if _, e = f.WriteAt(data, offset); e != nil {
			return e
		}
		if e = f.Sync(); e != nil {
			return e
		}
	} else {
		return errors.New("transfer_offset_invalid")
	}
	return nil
}

func (b *Broker) createTransferDirectory(id string) error {
	if e := os.MkdirAll(b.Directory, 0o700); e != nil {
		return e
	}
	info, e := os.Lstat(b.Directory)
	if e != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		return errors.New("transfer_store_unsafe")
	}
	if e = os.Mkdir(b.dir(id), 0o700); e != nil {
		return errors.New("transfer_id_conflict")
	}
	return nil
}

func publicationDestination(remote Remote, root string, r *Record) (string, string, bool, error) {
	taskRoot, e := checked(remote, root, r.Scope, true)
	if e != nil {
		return "", "", false, errors.New("transfer_path_unsafe")
	}
	parent := path.Dir(r.Request.Destination)
	if parent != "." {
		if _, e = checked(remote, taskRoot, parent, true); e != nil {
			return "", "", false, errors.New("transfer_path_unsafe")
		}
	}
	dest := path.Join(taskRoot, r.Request.Destination)
	existing, e := remote.Lstat(dest)
	exists := e == nil
	if e != nil && !errors.Is(e, fs.ErrNotExist) {
		return "", "", false, errors.New("transfer_destination_unavailable")
	}
	if exists && (!r.Request.Overwrite || (!existing.Mode().IsRegular() && !existing.IsDir())) {
		return "", "", false, errors.New("transfer_destination_exists")
	}
	return taskRoot, dest, exists, nil
}

func (b *Broker) publish(remote Remote, taskRoot, stage, dest string, exists bool, r *Record) error {
	if exists {
		r.Backup = path.Join(taskRoot, ".backup-"+r.ID)
		if e := b.save(r); e != nil {
			return e
		}
		if e := remote.Rename(dest, r.Backup); e != nil {
			return errors.New("transfer_replace_interrupted")
		}
	}
	if e := remote.Rename(stage, dest); e != nil {
		return errors.New("transfer_publish_interrupted")
	}
	return nil
}

func validRequest(args Request) bool {
	switch args.Direction {
	case "upload":
		return SafePath(args.Destination)
	case "download":
		return SafePath(args.Source)
	default:
		return false
	}
}
