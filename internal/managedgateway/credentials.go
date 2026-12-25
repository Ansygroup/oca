// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package managedgateway

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"ansy/oca/internal/credentials"
)

var credentialStorageEnabled = credentials.Enabled
var ErrCredentialMigrationRequired = errors.New("gateway credentials require explicit migration: run noca credentials migrate")

func privateGatewayPaths(v Manifest) []string {
	return []string{filepath.Join(v.TLSDir, "server", tlsKeyFilename), filepath.Join(v.TLSDir, "client", tlsKeyFilename), filepath.Join(v.JWTDir, signingKeyFilename)}
}

// SecureCredentialFiles is used by explicit migration and the service pre-start
// hook. Public certificate paths and gateway identity stay unchanged.
func SecureCredentialFiles(ctx context.Context, v Manifest, store *credentials.Store) error {
	for _, path := range privateGatewayPaths(v) {
		if err := store.ProtectFile(ctx, path, "gateway", v.Name+":"+path); err != nil {
			return err
		}
	}
	return nil
}

func prepareSecureGateway(ctx context.Context, v Manifest) error {
	store := credentials.Default()
	if !credentialStorageEnabled(store.Root) {
		return nil
	}
	for _, path := range privateGatewayPaths(v) {
		if _, err := os.Lstat(path + ".credential-ref"); os.IsNotExist(err) {
			if _, err := os.Lstat(path); err == nil && !credentials.IsRuntimePath(path) {
				return ErrCredentialMigrationRequired
			}
			return nil
		} else if err != nil {
			return err
		}
	}
	if err := SecureCredentialFiles(ctx, v, store); err != nil {
		return err
	}
	return PrepareRegistration(ctx, v, store, false)
}

func releaseSecureGateway(v Manifest) error {
	store := credentials.Default()
	if !credentialStorageEnabled(store.Root) {
		return nil
	}
	for _, path := range privateGatewayPaths(v) {
		if err := store.ReleaseProtectedFile(path); err != nil {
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

func persistGeneratedCredentials(ctx context.Context, destination, generated Manifest, store *credentials.Store) error {
	files := []gatewayCredentialFile{}
	for _, name := range []string{"server", "client"} {
		files = append(files, gatewayCredentialFile{filepath.Join(generated.TLSDir, name, tlsCertificateFilename), filepath.Join(destination.TLSDir, name, tlsCertificateFilename), false})
		files = append(files, gatewayCredentialFile{filepath.Join(generated.TLSDir, name, tlsKeyFilename), filepath.Join(destination.TLSDir, name, tlsKeyFilename), true})
	}
	files = append(files, gatewayCredentialFile{filepath.Join(generated.TLSDir, caCertificateFilename), filepath.Join(destination.TLSDir, caCertificateFilename), false})
	for _, name := range []string{signingKeyFilename, "public.pem", "kid"} {
		files = append(files, gatewayCredentialFile{filepath.Join(generated.JWTDir, name), filepath.Join(destination.JWTDir, name), name == signingKeyFilename})
	}
	for _, item := range files {
		if err := persistGatewayCredential(ctx, store, destination.Name, item); err != nil {
			return err
		}
	}
	if err := validateCredentialSet(ctx, destination); err != nil {
		return err
	}
	return os.RemoveAll(generated.TLSDir)
}

type gatewayCredentialFile struct {
	source, target string
	private        bool
}

func persistGatewayCredential(ctx context.Context, store *credentials.Store, name string, item gatewayCredentialFile) error {
	value, err := credentials.ReadPrivate(item.source, true)
	if err != nil {
		return err
	}
	if item.private {
		ref, err := store.Create(ctx, "gateway", name+":"+item.target, value)
		if err != nil {
			return err
		}
		if err := credentials.WritePrivate(item.target+".credential-ref", []byte(ref+"\n")); err != nil {
			return err
		}
		if err := store.ProtectFile(ctx, item.target, "gateway", name+":"+item.target); err != nil {
			return err
		}
	} else if err := credentials.WritePrivate(item.target, value); err != nil {
		return err
	}
	return nil
}
