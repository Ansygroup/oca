// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"testing"
	"time"
)

func TestGenerateServiceTLSMaterialCreatesVerifiedHostCertificate(t *testing.T) {
	now := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	material, err := generateServiceTLSMaterial("10.0.0.20", now)
	if err != nil {
		t.Fatalf("generateServiceTLSMaterial() error = %v", err)
	}
	caBlock, _ := pem.Decode([]byte(material.CACertificate))
	serverBlock, _ := pem.Decode([]byte(material.ServerCertificate))
	if caBlock == nil || serverBlock == nil {
		t.Fatal("generated TLS material is not valid PEM")
	}
	ca, err := x509.ParseCertificate(caBlock.Bytes)
	if err != nil {
		t.Fatalf("ParseCertificate(CA) error = %v", err)
	}
	server, err := x509.ParseCertificate(serverBlock.Bytes)
	if err != nil {
		t.Fatalf("ParseCertificate(server) error = %v", err)
	}
	roots := x509.NewCertPool()
	if len(ca.SubjectKeyId) == 0 || !bytes.Equal(server.AuthorityKeyId, ca.SubjectKeyId) {
		t.Fatal("server AuthorityKeyId must match the issued CA SubjectKeyId")
	}
	roots.AddCert(ca)
	if _, err := server.Verify(x509.VerifyOptions{Roots: roots, DNSName: "10.0.0.20", CurrentTime: now}); err != nil {
		t.Fatalf("server certificate verification error = %v", err)
	}
	if _, err := server.Verify(x509.VerifyOptions{
		Roots:       roots,
		DNSName:     "10.0.0.20",
		CurrentTime: now.Add(-serviceTLSClockSkewAllowance + time.Minute),
	}); err != nil {
		t.Fatalf("server certificate clock-skew verification error = %v", err)
	}
	if !server.IPAddresses[len(server.IPAddresses)-1].Equal(net.ParseIP("10.0.0.20")) {
		t.Fatalf("server IP SANs = %v, want target VM IP", server.IPAddresses)
	}
}

func TestSaveServiceTLSCAUsesPrivateLocalPermissions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := saveServiceTLSCA("vm-alpha", "certificate"); err != nil {
		t.Fatalf("saveServiceTLSCA() error = %v", err)
	}
	info, err := os.Stat(ServiceTLSCAPath("vm-alpha"))
	if err != nil {
		t.Fatalf("Stat(CA) error = %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("CA mode = %o, want 600", got)
	}
}
