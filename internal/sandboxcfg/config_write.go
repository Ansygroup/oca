// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandboxcfg

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
)

// lockedConfigRewrite holds the shared config lock while a field-specific
// command reads the current config and emits its replacement on stdout.
func lockedConfigRewrite(script, confirmation string) string {
	const transaction = `import fcntl,os,subprocess,sys,tempfile
from pathlib import Path
p=Path(sys.argv[1])
lock=os.open(str(p)+".lock",os.O_CREAT|os.O_RDWR,0o600)
fcntl.flock(lock,fcntl.LOCK_EX)
result=subprocess.run(["sh","-c",sys.argv[2]],env=dict(os.environ,NOCA_CONFIG=str(p)),capture_output=True)
sys.stderr.buffer.write(result.stderr)
if result.returncode:
    sys.exit(result.returncode)
fd,name=tempfile.mkstemp(dir=p.parent)
try:
    os.fchmod(fd,p.stat().st_mode & 0o777)
    with os.fdopen(fd,"wb") as f: f.write(result.stdout)
    os.replace(name,p)
finally:
    if os.path.exists(name): os.unlink(name)
print(sys.argv[3])
`
	return "python3 -c " + shellQuote(transaction) + " " + shellQuote(ConfigPath) + " " + shellQuote(script) + " " + shellQuote(confirmation)
}

func replaceSandboxConfig(ctx context.Context, runtime CommandRunner, target, path string, before, after []byte) error {
	// Serialize managed writers across replacement of the config inode, then
	// reject stale reads. Atomic rename alone cannot protect the check/write gap.
	const script = `import base64,fcntl,hashlib,os,sys,tempfile
from pathlib import Path
p=Path(sys.argv[1])
lock=os.open(str(p)+".lock",os.O_CREAT|os.O_RDWR,0o600)
fcntl.flock(lock,fcntl.LOCK_EX)
if hashlib.sha256(p.read_bytes()).hexdigest()!=sys.argv[2]:
    raise SystemExit("agent config changed during profile synchronization")
fd,name=tempfile.mkstemp(dir=p.parent)
try:
    os.fchmod(fd,p.stat().st_mode & 0o777)
    with os.fdopen(fd,"wb") as f: f.write(base64.b64decode(sys.argv[3]))
    os.replace(name,p)
finally:
    if os.path.exists(name): os.unlink(name)
`
	_, err := runtime.Run(ctx, "sandbox", "exec", "-n", target, "--no-tty", "--timeout", "10", "--", "python3", "-c", script, path, fmt.Sprintf("%x", sha256.Sum256(before)), base64.StdEncoding.EncodeToString(after))
	return err
}
