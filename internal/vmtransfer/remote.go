// SPDX-License-Identifier: Apache-2.0

package vmtransfer

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"ansy/oca/internal/vm"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Remote is intentionally filesystem-only. No command execution is exposed.
type Remote interface {
	Lstat(string) (os.FileInfo, error)
	ReadDir(string) ([]os.FileInfo, error)
	Mkdir(string) error
	Open(string) (io.ReadCloser, error)
	Create(string) (io.WriteCloser, error)
	Rename(string, string) error // SFTP v3 non-replacing rename, never posix-rename.
	Remove(string) error
	Close() error
}

type sftpRemote struct {
	client *sftp.Client
	ssh    *ssh.Client
	stop   func() bool
}

func (r *sftpRemote) Lstat(p string) (os.FileInfo, error)     { return r.client.Lstat(p) }
func (r *sftpRemote) ReadDir(p string) ([]os.FileInfo, error) { return r.client.ReadDir(p) }
func (r *sftpRemote) Mkdir(p string) error                    { return r.client.Mkdir(p) }
func (r *sftpRemote) Open(p string) (io.ReadCloser, error)    { return r.client.Open(p) }
func (r *sftpRemote) Create(p string) (io.WriteCloser, error) {
	return r.client.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
}
func (r *sftpRemote) Rename(a, b string) error { return r.client.Rename(a, b) }
func (r *sftpRemote) Remove(p string) error {
	f, e := r.client.Lstat(p)
	if e != nil {
		return e
	}
	if f.IsDir() {
		return r.client.RemoveDirectory(p)
	}
	return r.client.Remove(p)
}
func (r *sftpRemote) Close() error { r.stop(); _ = r.client.Close(); return r.ssh.Close() }

// Dial uses the same pinned SSH trust as VM management. Passwords never enter a frame.
func Dial(ctx context.Context, record vm.Record) (Remote, string, error) {
	address := net.JoinHostPort(record.Address, strconv.Itoa(record.Port))
	config := &ssh.ClientConfig{User: record.Username, Auth: []ssh.AuthMethod{ssh.Password(record.Password), ssh.KeyboardInteractive(func(_ string, _ string, q []string, _ []bool) ([]string, error) {
		a := make([]string, len(q))
		for i := range a {
			a[i] = record.Password
		}
		return a, nil
	})}, HostKeyCallback: vm.ManagedHostKeyCallback(), HostKeyAlgorithms: vm.ManagedHostKeyAlgorithms(record.Address, record.Port), Timeout: 15 * time.Second}
	conn, err := (&net.Dialer{Timeout: 15 * time.Second}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, "", errors.New("transfer_ssh_unavailable")
	}
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	c, ch, req, err := ssh.NewClientConn(conn, address, config)
	if err != nil {
		stop()
		_ = conn.Close()
		return nil, "", errors.New("transfer_ssh_unavailable")
	}
	_ = conn.SetDeadline(time.Time{})
	client := ssh.NewClient(c, ch, req)
	s, err := sftp.NewClient(client)
	if err != nil {
		stop()
		_ = client.Close()
		return nil, "", errors.New("transfer_sftp_unavailable")
	}
	r := &sftpRemote{client: s, ssh: client, stop: stop}
	home, err := s.Getwd()
	if err != nil {
		_ = r.Close()
		return nil, "", errors.New("transfer_home_unavailable")
	}
	return r, path.Join(home, ".noca-transfers"), nil
}

// Check every existing component; reject links and special files. The destination
// account is trusted: SFTP has no openat/no-follow primitive against a hostile VM.
func checked(r Remote, root, relative string, createParents bool) (string, error) {
	if !SafePath(relative) {
		return "", errors.New("transfer_path_invalid")
	}
	current := root
	for _, part := range append([]string{""}, strings.Split(relative, "/")...) {
		if part != "" {
			current = path.Join(current, part)
		}
		f, err := r.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) && createParents {
			// A parallel transfer may create this shared parent after Lstat.
			// Accept it only after checking the resulting directory below.
			f, err = createCheckedDirectory(r, current)
		}
		if err != nil {
			return "", err
		}
		if !f.IsDir() || f.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("transfer_path_unsafe")
		}
	}
	return current, nil
}

func remoteManifest(r Remote, root string) ([]Entry, error) {
	result := []Entry{}
	var total int64
	var walk func(string, string) error
	walk = func(p, rel string) error {
		if len(result) >= MaxEntries {
			return errors.New("transfer_size_limit")
		}
		f, err := r.Lstat(p)
		if err != nil {
			return err
		}
		e := Entry{Path: rel, Directory: f.IsDir()}
		if f.IsDir() {
			result = append(result, e)
			return walkChildren(r, p, rel, walk)
		}
		if !f.Mode().IsRegular() || f.Size() > MaxBytes-total {
			return errors.New("transfer_path_unsafe")
		}
		handle, err := r.Open(p)
		if err != nil {
			return err
		}
		e.SHA256, e.Size, err = Hash(handle)
		_ = handle.Close()
		if err != nil {
			return err
		}
		total += e.Size
		result = append(result, e)
		return nil
	}
	if err := walk(root, "."); err != nil {
		return nil, err
	}
	return result, Validate(result)
}

func walkChildren(r Remote, p, rel string, walk func(string, string) error) error {
	children, err := r.ReadDir(p)
	if err != nil {
		return err
	}
	sort.Slice(children, func(i, j int) bool { return children[i].Name() < children[j].Name() })
	for _, c := range children {
		if !SafePath(c.Name()) || strings.Contains(c.Name(), "/") {
			return errors.New("transfer_path_invalid")
		}
		if err := walk(path.Join(p, c.Name()), path.Join(rel, c.Name())); err != nil {
			return err
		}
	}
	return nil
}

func createCheckedDirectory(r Remote, current string) (os.FileInfo, error) {
	mkdirErr := r.Mkdir(current)
	info, err := r.Lstat(current)
	if err != nil && mkdirErr != nil {
		return nil, mkdirErr
	}
	return info, err
}
