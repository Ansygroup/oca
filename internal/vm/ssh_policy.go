// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

// This baseline targets the Ubuntu 24.04 OpenSSH server used by vm create.
// AEAD ciphers provide their own integrity protection; SHA-2 EtM MACs are
// configured explicitly for server policy completeness.
const (
	managedSSHCiphers = "chacha20-poly1305@openssh.com,aes256-gcm@openssh.com,aes128-gcm@openssh.com"
	managedSSHKEX     = "curve25519-sha256,curve25519-sha256@libssh.org,ecdh-sha2-nistp256,ecdh-sha2-nistp384,ecdh-sha2-nistp521,diffie-hellman-group14-sha256"
	managedSSHMACs    = "hmac-sha2-256-etm@openssh.com,hmac-sha2-512-etm@openssh.com"
)
