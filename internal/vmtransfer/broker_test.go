// SPDX-License-Identifier: Apache-2.0
package vmtransfer

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type localRemote struct{ failRename bool }

func (r *localRemote) Lstat(p string) (os.FileInfo, error) { return os.Lstat(p) }
func (r *localRemote) ReadDir(p string) ([]os.FileInfo, error) {
	es, e := os.ReadDir(p)
	var out []os.FileInfo
	for _, x := range es {
		f, err := x.Info()
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, e
}
func (r *localRemote) Mkdir(p string) error                 { return os.Mkdir(p, 0700) }
func (r *localRemote) Open(p string) (io.ReadCloser, error) { return os.Open(p) }
func (r *localRemote) Create(p string) (io.WriteCloser, error) {
	return os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
}
func (r *localRemote) Rename(a, b string) error {
	if r.failRename {
		return errors.New("connection lost")
	}
	if _, e := os.Lstat(b); e == nil {
		return os.ErrExist
	}
	return os.Rename(a, b)
}
func (r *localRemote) Remove(p string) error { return os.Remove(p) }
func (r *localRemote) Close() error          { return nil }

func fixture(t *testing.T) (*Broker, *localRemote, string) {
	t.Helper()
	remote := &localRemote{}
	root := filepath.Join(t.TempDir(), "remote")
	b := &Broker{Directory: filepath.Join(t.TempDir(), "store"), Binding: "vm1", Connect: func(context.Context) (Remote, string, error) { return remote, root, nil }}
	return b, remote, root
}
func entry(p, data string) Entry {
	h, n, _ := Hash(strings.NewReader(data))
	return Entry{Path: p, Size: n, SHA256: h}
}
func call(t *testing.T, b *Broker, action, id string, args Request, entries []Entry, index int, offset int64, data string) (map[string]any, error) {
	t.Helper()
	return b.Handle(context.Background(), strings.Repeat("a", 64), "sandbox", "task", action, id, args, entries, index, offset, base64.StdEncoding.EncodeToString([]byte(data)))
}
func upload(t *testing.T, b *Broker, id, dest, data string, overwrite bool) (map[string]any, error) {
	t.Helper()
	_, e := call(t, b, "begin", id, Request{Direction: "upload", Source: "/tmp/input", Destination: dest, Overwrite: overwrite}, []Entry{entry(".", data)}, 0, 0, "")
	if e != nil {
		return nil, e
	}
	if _, e = call(t, b, "chunk", id, Request{}, nil, 0, 0, data); e != nil {
		return nil, e
	}
	return call(t, b, "finish", id, Request{}, nil, 0, 0, "")
}
func TestFileFolderRoundTripAndOverwrite(t *testing.T) {
	b, _, root := fixture(t)
	id := ID("scope", "file")
	first, e := upload(t, b, id, "file.txt", "original", false)
	if e != nil {
		t.Fatal(e)
	}
	if first["state"] != "completed" {
		t.Fatal(first)
	}
	if _, e = upload(t, b, ID("scope", "collision"), "file.txt", "replacement", false); e == nil || e.Error() != "transfer_destination_exists" {
		t.Fatal(e)
	}
	p := first["destination"].(string)
	if data, _ := os.ReadFile(p); string(data) != "original" {
		t.Fatal(string(data))
	}
	replaced, e := upload(t, b, ID("scope", "replace"), "file.txt", "replacement", true)
	if e != nil {
		t.Fatal(e)
	}
	if data, _ := os.ReadFile(replaced["backup"].(string)); string(data) != "original" {
		t.Fatal(string(data))
	}
	id = ID("scope", "folder")
	entries := []Entry{{Path: ".", Directory: true}, {Path: "empty", Directory: true}, entry("file.txt", "hello")}
	if _, e = call(t, b, "begin", id, Request{Direction: "upload", Source: "/tmp/folder", Destination: "folder"}, entries, 0, 0, ""); e != nil {
		t.Fatal(e)
	}
	if _, e = call(t, b, "chunk", id, Request{}, nil, 2, 0, "hello"); e != nil {
		t.Fatal(e)
	}
	if _, e = call(t, b, "finish", id, Request{}, nil, 0, 0, ""); e != nil {
		t.Fatal(e)
	}
	download := ID("scope", "download")
	r, e := call(t, b, "begin", download, Request{Direction: "download", Source: "folder", Destination: "downloaded"}, nil, 0, 0, "")
	if e != nil {
		t.Fatal(e)
	}
	if r["state"] != "ready" {
		t.Fatal(r)
	}
	r, e = call(t, b, "read", download, Request{}, nil, 2, 0, "")
	if e != nil || r["data"] != base64.StdEncoding.EncodeToString([]byte("hello")) {
		t.Fatal(r, e)
	}
	if _, e = os.Stat(filepath.Join(root, strings.Repeat("a", 64), "folder", "empty")); e != nil {
		t.Fatal(e)
	}
}
func TestChunkRetryAndInterruptedCommit(t *testing.T) {
	b, remote, _ := fixture(t)
	id := ID("scope", "retry")
	args := Request{Direction: "upload", Source: "/tmp/file", Destination: "file"}
	if _, e := call(t, b, "begin", id, args, []Entry{entry(".", "abc")}, 0, 0, ""); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 2; i++ {
		if _, e := call(t, b, "chunk", id, Request{}, nil, 0, 0, "abc"); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := call(t, b, "chunk", id, Request{}, nil, 0, 0, "xyz"); e == nil {
		t.Fatal("conflicting replay accepted")
	}
	remote.failRename = true
	if _, e := call(t, b, "finish", id, Request{}, nil, 0, 0, ""); e == nil {
		t.Fatal("commit should be uncertain")
	}
	remote.failRename = false
	if _, e := call(t, b, "finish", id, Request{}, nil, 0, 0, ""); e == nil {
		t.Fatal("uncertain commit replayed")
	}
	args.TransferID = id
	r, e := call(t, b, "begin", ID("scope", "resume"), args, nil, 0, 0, "")
	if e != nil || r["state"] != "unknown" {
		t.Fatal(r, e)
	}
}
func TestManifestAndScopeBoundaries(t *testing.T) {
	for _, p := range []string{"../escape", "/absolute", "C:/windows", "a\\b", "CON.txt", "a.", "a//b", "a/../b", "x\x00y"} {
		if SafePath(p) {
			t.Errorf("accepted %q", p)
		}
	}
	for _, m := range [][]Entry{{entry("not-root", "x")}, {{Path: ".", Directory: true}, entry("A", "x"), entry("a", "x")}, {{Path: ".", Directory: true}, entry("missing/file", "x")}} {
		if Validate(m) == nil {
			t.Fatal("accepted invalid manifest", m)
		}
	}
	b, _, _ := fixture(t)
	id := ID("scope", "file")
	if _, e := upload(t, b, id, "file", "secret", false); e != nil {
		t.Fatal(e)
	}
	if _, e := b.Handle(context.Background(), strings.Repeat("b", 64), "sandbox", "other", "status", id, Request{}, nil, 0, 0, ""); e == nil {
		t.Fatal("cross-task access")
	}
	b.Binding = "different-vm"
	if _, e := call(t, b, "status", id, Request{}, nil, 0, 0, ""); e == nil {
		t.Fatal("changed VM accepted")
	}
}

func TestRemoteSymlinkRejected(t *testing.T) {
	b, _, root := fixture(t)
	if e := os.Mkdir(root, 0700); e != nil {
		t.Fatal(e)
	}
	outside := t.TempDir()
	if e := os.Symlink(outside, filepath.Join(root, strings.Repeat("a", 64))); e != nil {
		t.Fatal(e)
	}
	if _, e := upload(t, b, ID("scope", "link"), "escape", "x", false); e == nil {
		t.Fatal("followed symlink")
	}
	if files, _ := os.ReadDir(outside); len(files) != 0 {
		t.Fatal("wrote outside root")
	}
}

func TestRevocationBeforePublication(t *testing.T) {
	b, _, root := fixture(t)
	scope := strings.Repeat("a", 64)
	id := ID(scope, "revoked")
	if _, e := call(t, b, "begin", id, Request{Direction: "upload", Source: "input", Destination: "output"}, []Entry{entry(".", "hello")}, 0, 0, ""); e != nil {
		t.Fatal(e)
	}
	if _, e := call(t, b, "chunk", id, Request{}, nil, 0, 0, "hello"); e != nil {
		t.Fatal(e)
	}
	_, e := b.Handle(context.Background(), scope, "sandbox", "task", "finish", id, Request{}, nil, 0, 0, "", func() error { return errors.New("revoked") })
	if e == nil || e.Error() != "transfer_authorization_expired" {
		t.Fatal(e)
	}
	if _, e = os.Lstat(filepath.Join(root, scope, "output")); !os.IsNotExist(e) {
		t.Fatalf("destination published: %v", e)
	}
	result, e := call(t, b, "status", id, Request{}, nil, 0, 0, "")
	if e != nil || result["state"] != "unknown" {
		t.Fatal(result, e)
	}
}

func TestUploadedRootsAreInstanceBound(t *testing.T) {
	directory := t.TempDir()
	if e := RecordInput(directory, "one", "/tmp/inputs/", "/local/reference.png", false); e != nil {
		t.Fatal(e)
	}
	if e := RecordInput(directory, "one", "/tmp/inputs/", "/local/reference.png", false); e != nil {
		t.Fatal(e)
	}
	b := &Broker{Directory: directory, Instance: "one"}
	roots, e := b.Inputs()
	if e != nil || len(roots) != 1 || roots[0] != "/tmp/inputs/reference.png" {
		t.Fatal(roots, e)
	}
	b.Instance = "two"
	roots, e = b.Inputs()
	if e != nil || len(roots) != 0 {
		t.Fatal(roots, e)
	}
}

func TestFileUploadExactDestination(t *testing.T) {
	directory := t.TempDir()
	if e := RecordInput(directory, "one", "/tmp/exact-file", "/local/reference.png", false); e != nil {
		t.Fatal(e)
	}
	b := &Broker{Directory: directory, Instance: "one"}
	roots, e := b.Inputs()
	if e != nil || len(roots) != 1 || roots[0] != "/tmp/exact-file" {
		t.Fatal(roots, e)
	}
}
