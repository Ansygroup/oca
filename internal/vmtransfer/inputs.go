// SPDX-License-Identifier: Apache-2.0

package vmtransfer

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/gofrs/flock"
)

// RecordInput records only a successful public sandbox upload, never a path
// nominated by a sandbox request. Grants are tied to the sandbox instance.
func RecordInput(directory, instance, destination, source string, sourceDirectory bool) error {
	if instance == "" || !strings.HasPrefix(destination, "/") {
		return nil
	}
	// Match OpenShell upload placement and the CLI's collision probe. Files
	// can name an exact destination; directories always retain their basename.
	root := path.Clean(destination)
	if sourceDirectory || strings.HasSuffix(destination, "/") || path.Dir(destination) == "/" {
		root = path.Join(destination, filepath.Base(source))
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	filename := filepath.Join(directory, "inputs-"+ID(instance, "inputs")+".json")
	lock := flock.New(filename + ".lock")
	if err := lock.Lock(); err != nil {
		return err
	}
	defer func() { _ = lock.Unlock() }()
	roots, err := readInputs(filename)
	if err != nil {
		return err
	}
	for _, old := range roots {
		if old == root {
			return nil
		}
	}
	roots = append(roots, root)
	data, err := json.Marshal(roots)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(directory, "inputs-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filename)
}
func readInputs(filename string) ([]string, error) {
	info, err := os.Lstat(filename)
	if os.IsNotExist(err) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, os.ErrPermission
	}
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}
	var roots []string
	err = json.Unmarshal(data, &roots)
	return roots, err
}
func (b *Broker) Inputs() ([]string, error) {
	return readInputs(filepath.Join(b.Directory, "inputs-"+ID(b.Instance, "inputs")+".json"))
}
