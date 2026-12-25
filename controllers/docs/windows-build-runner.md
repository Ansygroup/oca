# Windows native builds

The Windows job in `.github/workflows/build-controllers.yml` runs on `windows-2025`. It builds AMD64 controller executables with the secure-runtime scripts, stages the package, verifies native binaries, and retains the archive and build evidence. See [development](development.md) for release orchestration.

## Toolchain and runtime

The build requires MSVC x64 tools, the Windows SDK, CMake/CTest, Git, and bootstrap Python. `scripts/build_secure_windows.ps1` invokes the pinned source/build recipe in `scripts/build_secure_windows.py`. Downloads use Windows PowerShell HTTPS and the Windows certificate store, and every source archive/patch is checked against its pinned SHA-256.

Selected Python extensions are rebuilt with patched native inputs. A `sitecustomize.py` loader selects the rebuilt zlib, pyexpat, and `_elementtree` extensions; packaged executables install the corresponding PyInstaller runtime hook. Missing extensions prevent startup. A separately built shared zlib supplies dependencies that load `zlib1.dll`; artifact verification checks its hash. The shared build uses a separate install directory so Pillow/lxml cannot
accidentally select its import library: both `z.lib` and `zlib.lib` for those
builds point to patched static zlib. During packaging, collected `zlib1.dll`
copies are replaced while preserving their destination paths. Build evidence
records the replacement SHA-256; verification rejects a different bundled copy.

The startup loader is needed because the pinned Python runtime contains built-in
native modules. It gives the rebuilt extensions precedence in source execution;
the PyInstaller hook establishes the corresponding behavior in each executable.
A successful source import alone is insufficient: smoke checks and archive hash
inspection must establish which extension and DLL bytes were actually bundled.

## Local build

From `controllers/` in a developer PowerShell with the toolchain available:

```powershell
.\scripts\build_secure_windows.ps1
```

Inspect the script and pinned `security/windows-sources.json` and `security/native-sources.json` before selecting or updating toolchain inputs. Certificate failures require correcting the runner account's trust/proxy configuration; TLS verification is not disabled. Package installation also uses pip's trust configuration.

## Evidence and qualification

The build recipe records extension, wheel, and DLL hashes, and the workflow
retains package/build evidence for inspection. Keep these records with the
archive when investigating a security scan. A patched library may retain its
upstream version string; compare binary hashes and patch inputs rather than
accepting or dismissing a finding solely from the reported version.

Native build success does not qualify input on every Windows desktop. Verify interactive session access, DPI awareness, UI Automation, target integrity levels, screenshot capture, and cleanup with the [Windows visual guide](../computer_controller/docs/windows-visual-adapter.md) and [semantic guide](../computer_controller/docs/windows-uia-semantic-provider.md).
