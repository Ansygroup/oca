// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package managedgateway

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"ansy/oca/internal/credentials"
)

func RegistrationProtected(v Manifest) bool {
	_, err := os.Lstat(filepath.Join(v.TLSDir, "client", tlsKeyFilename) + ".credential-ref")
	return err == nil
}

func registrationReference(v Manifest) string {
	return filepath.Join(filepath.Dir(v.TLSDir), "registration.credential-ref")
}

func registrationUserPath(v Manifest) (string, error) {
	if filepath.Base(v.Name) != v.Name || v.Name == "." || v.Name == "" {
		return "", credentials.ErrDenied
	}
	root := os.Getenv("XDG_CONFIG_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, ".config")
	}
	if !filepath.IsAbs(root) {
		return "", credentials.ErrDenied
	}
	return filepath.Join(root, "openshell", "gateways", v.Name), nil
}

// RegistrationConfigDirectory contains every upstream import, temporary copy,
// and backup on tmpfs. Upstream writes whole directories during mTLS import.
func RegistrationConfigDirectory(v Manifest) (string, error) {
	root, err := credentials.RuntimeDirectory()
	if err != nil {
		return "", err
	}
	root = filepath.Join(root, credentials.RuntimeName("gateway-registration:"+v.Name))
	return root, credentials.EnsureDirectory(root)
}

func registrationRuntimePath(v Manifest) (string, error) {
	root, err := RegistrationConfigDirectory(v)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "openshell", "gateways", v.Name), nil
}

func readRegistration(root string) (map[string][]byte, error) {
	files := map[string][]byte{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return credentials.ErrDenied
		}
		if entry.IsDir() {
			return nil
		}
		if len(files) >= 64 {
			return credentials.ErrCorrupt
		}
		raw, err := credentials.ReadPrivate(path, true)
		if err != nil {
			return err
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files[name] = raw
		return nil
	})
	return files, err
}

func writeRegistration(root string, files map[string][]byte) error {
	for name, raw := range files {
		if filepath.IsAbs(name) || name == "." || strings.HasPrefix(filepath.Clean(name), "..") {
			return credentials.ErrCorrupt
		}
		if err := credentials.WritePrivate(filepath.Join(root, name), raw); err != nil {
			return err
		}
	}
	return nil
}

func linkRegistration(source, target string, replace bool) error {
	if info, err := os.Lstat(source); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(source)
			if err != nil || link != target {
				return credentials.ErrDenied
			}
			return nil
		}
		if !replace {
			return ErrCredentialMigrationRequired
		}
		if err := os.RemoveAll(source); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := credentials.EnsureDirectory(filepath.Dir(source)); err != nil {
		return err
	}
	return os.Symlink(target, source)
}

// PersistRegistration snapshots metadata and mTLS material inside the vault
// before publishing the memory-backed registration to the ordinary CLI path.
func PersistRegistration(ctx context.Context, v Manifest, store *credentials.Store) error {
	target, err := registrationRuntimePath(v)
	if err != nil {
		return err
	}
	files, err := readRegistration(target)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return credentials.ErrCorrupt
	}
	raw, _ := json.Marshal(files)
	ref, err := store.Create(ctx, "gateway", v.Name+":registration", raw)
	if err != nil {
		return err
	}
	if err := credentials.WritePrivate(registrationReference(v), []byte(ref+"\n")); err != nil {
		return err
	}
	source, err := registrationUserPath(v)
	if err != nil {
		return err
	}
	return linkRegistration(source, target, false)
}

func PrepareRegistration(ctx context.Context, v Manifest, store *credentials.Store, migrate bool) error {
	if !RegistrationProtected(v) {
		return nil
	}
	source, err := registrationUserPath(v)
	if err != nil {
		return err
	}
	target, err := registrationRuntimePath(v)
	if err != nil {
		return err
	}
	raw, err := credentials.ReadPrivate(registrationReference(v), false)
	if os.IsNotExist(err) {
		return migrateRegistration(ctx, v, store, source, target, migrate)
	}
	if err != nil {
		return err
	}
	archive, err := store.Read(ctx, strings.TrimSpace(string(raw)))
	if err != nil {
		return err
	}
	var files map[string][]byte
	if json.Unmarshal(archive, &files) != nil {
		return credentials.ErrCorrupt
	}
	if _, err := os.Stat(filepath.Join(target, "metadata.json")); os.IsNotExist(err) {
		if err := writeRegistration(target, files); err != nil {
			return err
		}
	}
	return linkRegistration(source, target, migrate)
}

// RetireCredentials is called after the owned service and registration have
// been removed. Reference files remain available until all deletes succeed.
func RetireCredentials(ctx context.Context, v Manifest, store *credentials.Store) error {
	paths := append(privateGatewayPaths(v), strings.TrimSuffix(registrationReference(v), ".credential-ref"))
	for _, path := range paths {
		raw, err := credentials.ReadPrivate(path+".credential-ref", false)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		ref := strings.TrimSpace(string(raw))
		if err := store.Delete(ctx, ref); err != nil {
			return err
		}
		if err := credentials.ReleaseRuntime(ref); err != nil {
			return err
		}
	}
	if RegistrationProtected(v) {
		root, err := RegistrationConfigDirectory(v)
		if err != nil {
			return err
		}
		return os.RemoveAll(root)
	}
	return nil
}

func migrateRegistration(ctx context.Context, v Manifest, store *credentials.Store, source, target string, migrate bool) error {
	if info, err := os.Lstat(source); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	} else if info.Mode()&os.ModeSymlink != 0 {
		return credentials.ErrDenied
	}
	if !migrate {
		return ErrCredentialMigrationRequired
	}
	files, err := readRegistration(source)
	if err != nil {
		return err
	}
	archive, _ := json.Marshal(files)
	ref, err := store.Create(ctx, "gateway", v.Name+":registration", archive)
	if err != nil {
		return err
	}
	if err := writeRegistration(target, files); err != nil {
		return err
	}
	if err := credentials.WritePrivate(registrationReference(v), []byte(ref+"\n")); err != nil {
		return err
	}
	return linkRegistration(source, target, true)
}
