# SSH transport security

CLI provisioning, connectivity checks, and desktop tunnels use encrypted SSH
connections through `golang.org/x/crypto/ssh`. Every connection verifies the
server's host key using `~/.noca/known_hosts` (mode `0600`). By default, an
unknown key is trusted on first use (TOFU); a changed key is rejected.

## Managed Multipass VMs

`noca vm create` installs the following server-side baseline on the base VM
and each clone, including clones of an existing base:

```text
Ciphers chacha20-poly1305@openssh.com,aes256-gcm@openssh.com,aes128-gcm@openssh.com
KexAlgorithms curve25519-sha256,curve25519-sha256@libssh.org,ecdh-sha2-nistp256,ecdh-sha2-nistp384,ecdh-sha2-nistp521,diffie-hellman-group14-sha256
MACs hmac-sha2-256-etm@openssh.com,hmac-sha2-512-etm@openssh.com
```

These settings are written alongside the existing password-authentication
settings in `/etc/ssh/sshd_config.d/00-noca-password-auth.conf`. The CLI runs
`sshd -t` before restarting SSH. The permitted ciphers provide authenticated
encryption (AEAD), so they do not negotiate a separate MAC. The MAC allowlist
is an explicit server setting, not a separate integrity layer for AEAD.
Already-running VMs are not modified retroactively.

## Existing VMs and physical machines (BYOVM)

The CLI does **not** rewrite a BYOVM's SSH daemon algorithm configuration.
The owner should provide an OpenSSH server with algorithms compatible with
the baseline above; on other SSH servers, use equivalent modern settings.
Apply and validate changes through the owner's configuration-management
process, retaining console access in case SSH configuration is incorrect.

After registration, inspect the actual connection:

```bash
noca vm test <vm-name> --ssh-details
noca vm test <vm-name> --ssh-details --output json
```

This authenticates and opens an SSH session without executing a remote
command. It reports the negotiated key exchange, host-key algorithm and
verified SHA-256 fingerprint, and the cipher/MAC in each direction. The
diagnostic reports rather than enforces the managed baseline on a BYOVM.
Without `--ssh-details`, `vm test` retains its existing output.

## Pin a host key before first use

TOFU cannot protect against interception on the first connection. When this
is in scope, obtain the VM's **public** host key through a trusted console or
administrator channel. For example, on the target console:

```bash
cat /etc/ssh/ssh_host_ed25519_key.pub
ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub
```

Transfer the public key to the CLI machine and verify its fingerprint over
that trusted channel. Before `vm add` or any CLI connection to the target:

```bash
noca vm trust --host 192.0.2.10 --port 22 --host-key-file ./vm-host.pub
```

Use the exact hostname/IP and port used for registration. The command accepts
one raw public key, never a private key or a host certificate. Repeating the
same pin is harmless; trying to replace a different trusted key fails. Do not
treat an unverified network `ssh-keyscan` result as an out-of-band trusted key.
Without a pin, the existing TOFU behavior remains unchanged.

## Desktop and tool-service transports

By default, `vm tunnel` binds the CLI's HTTP listener to local loopback and forwards it
over a verified SSH connection to the target's `localhost:6080` noVNC server.
The browser-to-loopback hop is HTTP, but traffic crossing the host-to-VM
network is encrypted by SSH. A direct BYOVM noVNC URL does not use this tunnel;
prefer `vm tunnel` rather than exposing its HTTP server over the network.

The computer-use, browser-use, and terminal-use APIs use HTTPS on ports
`8000`, `8001`, and `8002`, respectively, with the VM's CA verification and
service bearer-token authentication. Port `8002` is not a desktop/noVNC port.

References: [OpenSSH server configuration](https://man.openbsd.org/sshd_config)
and [Go SSH connection metadata](https://pkg.go.dev/golang.org/x/crypto/ssh#AlgorithmsConnMetadata).
