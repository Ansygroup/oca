# GPL/LGPL use and linking report

Scope: the current Ubuntu 24.04 agent Dockerfile, Linux AMD64 and ARM64. The
Apache-2.0 Python agent imports its dependencies and starts external tools through
subprocess interfaces. Reviewed ELF dependencies show no added NVIDIA proprietary
shared library. No proprietary object is statically linked into the agent wheel.

NVIDIA model providers and target services are accessed across HTTP, SSH, or
process boundaries. They are not library inputs to these binaries. This report
does not classify every user-selected remote service or executable as open source.

## Added software with GPL/LGPL terms

| Component | Applicable terms and use | Linking / process boundary | Connection to NVIDIA proprietary software |
| --- | --- | --- | --- |
| sshpass 1.09 | GPL-2.0-or-later; retained command tool. VM artifact transfers use the host relay. | Separate executable; dynamically links glibc. No agent static link. | A task command can launch the executable. VM transfer credentials remain with the host broker. No proprietary library is linked. |
| libreadline8t64 8.2 | GPL-3.0-or-later for readline library; other files have their own terms. Installed for Python's optional readline module. | Python readline extension dynamically links `libreadline.so.8`. Agent CLI startup did not import readline. Interactive Python can load it. | No observed proprietary link. The Apache-2.0 agent runs in Python; the optional extension boundary is explicit. |
| libkeyutils1 1.6.3 | LGPL-2.0-or-later library. GPL utilities in the source package are not this library. | `/usr/bin/ssh` links through Kerberos/GSSAPI to `libkeyutils.so.1`; dynamic linking. | Agent invokes SSH as a child process. No proprietary library link was observed. |
| adduser 3.137ubuntu1 | GPL-2.0-or-later; account maintenance utility installed as a dependency. | Separate script/process; not imported into the agent. Image creation uses `useradd` from the base. | No observed proprietary linkage. |
| ca-certificates 20261130ubuntu0.24.04.1 | GPL-2.0-or-later update helper; trust data uses MPL-2.0 and retained terms. | Helper runs during package installation/maintenance. TLS libraries read certificate data; no GPL helper linking. | Agent HTTPS uses the resulting trust store. No proprietary library link. |
| netbase 6.4 | GPL-2.0-or-later configuration/data package. | OS protocol/service lookup data; no static or dynamic library. | No proprietary linking; system consumers read data files. |
| python3-pip / python3-pip-whl 24.0 | pip uses permissive terms; vendored chardet uses LGPL-2.1-or-later. Exact per-file terms are retained. | pip/venv run as Python tools in separate command invocations. Vendored modules remain replaceable files or wheel members. Agent CLI does not import pip. | No observed proprietary link. User-installed packages need their own review. |

Python, OpenSSH and these tools dynamically use approved-base glibc. The final
image retains shared libraries and their notices; it does not statically fold
LGPL system libraries into the application wheel. Users can replace a shared
library or rebuild an image using the delivered sources and Dockerfile. Signature
verification in the Go CLI is a separate deployment policy; it does not remove
these source files or turn dynamic links into static links.

## Source-package terms that do not describe runtime GPL linking

| Source identity | Distinction |
| --- | --- |
| python3.12 / python3-defaults | Python uses Python/PSF and incorporated-code terms. References to GPL compatibility in its notice are not a GPL license on Python. Optional readline linkage is covered above. |
| openssl 3.0.13 | Runtime OpenSSL is Apache-2.0. GPL/Artistic helper scripts and distribution material in the source copyright remain source-only terms. Cryptography's separate OpenSSL 4.0.3 is also Apache-2.0 and statically linked into its wheel. |
| sqlite3 3.45.1 | SQLite runtime has an explicit public-domain dedication. GPL packaging/build files do not make the installed SQLite library GPL. |
| wheel 0.42.0 | Runtime wheel code uses MIT/Apache terms. GPL-3.0-only applies to the specified Debian packaging files; these sources are delivered with their original notices. |
| krb5 1.20.1 | Copyright includes BSD/GPL choices for specified files. BSD terms are selected where offered; do not label all Kerberos runtime libraries GPL. Its dynamic libkeyutils dependency is covered above. |
| FreeType 2.14.3 / zstd 1.5.7 | FTL and BSD-3-Clause options are selected, respectively. Attribution states those choices. |
| xz/liblzma | Bundled liblzma 5.8.4 uses 0BSD. GPL xz tools are not shipped from that archive. Base liblzma sources are separately covered by the base source supplement. |

Pillow publisher metadata lists optional FriBiDi (LGPL-2.1-or-later) and
libimagequant (GPL-3.0-or-later). Neither was found in the inspected feature or
ELF evidence. They are not represented as installed runtime components. Recheck
actual wheel contents after any version or platform change.

The delivered Cargo source closure includes optional target/test dependencies.
For `r-efi` / `r-efi-alloc`, use the MIT option where offered; for `self_cell`,
use Apache-2.0. Their full declared alternatives are retained in
`SOURCE_LICENSES.json`. A Cargo.lock entry alone does not establish runtime
linking. MPL source files and notices are retained in the corresponding sources.

## Inherited base context

The approved base also supplies these runtime components. Their exact versions
and original per-file notices are retained inside the image. This table records
use and linking without restoring a full base inventory to the additions summary.

| Inherited components | Use and linkage | NVIDIA proprietary connection |
| --- | --- | --- |
| glibc / libcrypt | LGPL system libraries dynamically used by Python and command executables. | No proprietary library link observed. |
| libseccomp2 (LGPL-2.1-only) | Agent write guard loads `libseccomp.so.2` through ctypes in Python. Dynamic linking in the agent process. | Caller is the Apache-2.0 agent, not an observed proprietary object. |
| procps / libproc2 | GPL process utilities run as child commands; the procps library uses its LGPL terms and dynamic links. | Used for local process inspection; no proprietary library link observed. |
| Bash, coreutils, grep, findutils, diffutils, gzip, sed, tar, mawk | Separate shell/command processes, GPL terms as specified per file. | Agent or task commands can invoke them; no static agent link. |
| APT/libapt, dpkg, gpgv, base/account/init helpers, mount/util-linux, e2fsprogs/logsave | Package, account, filesystem and system maintenance commands. They run separately when used; libapt is dynamically used by APT tools. Exact GPL/helper exceptions remain in notices. | Build/OS maintenance interface; no observed proprietary library link. |
| libacl, libattr, libaudit, libblkid, libmount, libsmartcols, libcap-ng, libsemanage, libsepol | Shared OS libraries use the stated LGPL/per-file terms. System utilities dynamically load them; not statically folded into the agent wheel. | No proprietary library link observed. |
| libsystemd, libudev, libnpth | Shared LGPL system support libraries, loaded by OS utilities when needed. | No proprietary library link observed. |
| libassuan, libgcrypt, libgpg-error, GnuTLS, libtasn1 | Dynamic LGPL crypto/transport libraries in the base's package/verification tool chain. | No proprietary library link observed. |
| libgmp, libnettle, libhogweed, libidn2, libunistring | Dynamic math/text/crypto support. LGPL options are selected where alternatives exist; exact per-file terms are retained. | No proprietary library link observed. |
| GCC runtime (libgcc/libstdc++) | Dynamic runtime support, GPL-3.0 with the GCC Runtime Library Exception where applicable. Compiler tools are not added to the final image. | No proprietary object is included by this build. |
| Perl runtime | Separate interpreter; Artistic option selected where offered; incorporated terms stay in notices. | Maintenance commands only; no agent static link. |

Some broad base copyright files include GPL source tests or packaging even when
the runtime library is permissive (for example bzip2, LZ4, libffi, libzstd,
libuuid, libcap and OpenSSL). Those files are preserved; a GPL keyword does not
establish GPL runtime linking. The exact applicable terms remain attached to the
covered files. No added NVIDIA proprietary library was observed in the reviewed
ELF dependency chains. Recheck this report if a future layer adds one.

## Evidence and change control

Package versions and exact per-file terms are in `licenses.json` and
`third_party/licenses/ubuntu-sources/`. Sources and patches are delivered at
`/opt/noca/open-source/sources/`. The source index records hashes and locations.
The source plan records native library features, publisher SBOMs and build recipes.

The retained `LINKAGE.json` records runtime imports, ELF dependencies, and native
library observations from the inspected build. Repeat the package, feature and
linking checks for a new dependency set. This is a technical usage record, not
an assertion that OSRB or Product Legal has approved a release.
