# Third-party notices

MineGo Launcher's own code is licensed under the MIT License ([LICENSE](LICENSE)).
It includes or links the third-party works listed here. Every file that
contains copied or adapted third-party code says so in its header
(AGENTS.md §7); this file collects them. Add an entry in the same pull request
that adds such code or a new dependency.

Every licence below is compatible with MIT: each allows use, modification and
redistribution in source and binary form as long as its copyright notice and
licence text travel with the code. So:

- Source: adapted files keep their upstream copyright header.
- Binaries: every release package ships `LICENSE`, this file and the licence
  texts of the modules in section 2 (the release task, docs/ROADMAP.md, does
  this). No module in section 2 has an Apache-2.0 `NOTICE` file to reproduce
  (checked 2026-12-09).
- Code under GPL or other copyleft or non-open licences is never copied, only
  studied for behaviour (section 3).

## 1. Source code included in this repository

| MineGo file | Derived from | Licence |
|---|---|---|
| `core/meta/types.go` | [syaniclauncher/minecraft-lib-golang](https://github.com/syaniclauncher/minecraft-lib-golang) `mcl/manifest.go` lines 16–215, commit `bcfeaa3584e414a915d9d3fc7f6a8641aa6fc04e` (reuse checklist item A1) | BSD-2-Clause, text below |
| `core/meta/rules.go` | [syaniclauncher/minecraft-lib-golang](https://github.com/syaniclauncher/minecraft-lib-golang) `mcl/rules.go` lines 1–107, commit `bcfeaa3584e414a915d9d3fc7f6a8641aa6fc04e` (reuse checklist item B1) | BSD-2-Clause, text below |
| `core/meta/inherit.go` | [syaniclauncher/minecraft-lib-golang](https://github.com/syaniclauncher/minecraft-lib-golang) `mcl/clientjson.go` lines 52–156, commit `bcfeaa3584e414a915d9d3fc7f6a8641aa6fc04e` (reuse checklist items A2, B2) | BSD-2-Clause, text below |
| `core/meta/maven.go` | [syaniclauncher/minecraft-lib-golang](https://github.com/syaniclauncher/minecraft-lib-golang) `mcl/install.go` lines 463–498 and `mcl/clientjson.go` lines 135–143, commit `bcfeaa3584e414a915d9d3fc7f6a8641aa6fc04e` (reuse checklist items A5, A2) | BSD-2-Clause, text below |
| `core/meta/libraries.go` | [syaniclauncher/minecraft-lib-golang](https://github.com/syaniclauncher/minecraft-lib-golang) `mcl/install.go` lines 436–461, commit `bcfeaa3584e414a915d9d3fc7f6a8641aa6fc04e` (reuse checklist item A6) | BSD-2-Clause, text below |
| `core/meta/osversion_windows.go` | [syaniclauncher/minecraft-lib-golang](https://github.com/syaniclauncher/minecraft-lib-golang) `mcl/platform_windows.go` lines 1–60, commit `bcfeaa3584e414a915d9d3fc7f6a8641aa6fc04e` (reuse checklist item A13) | BSD-2-Clause, text below |
| `core/meta/osversion_linux.go` | [syaniclauncher/minecraft-lib-golang](https://github.com/syaniclauncher/minecraft-lib-golang) `mcl/platform_unix.go` lines 1–24, commit `bcfeaa3584e414a915d9d3fc7f6a8641aa6fc04e` (reuse checklist item A13) | BSD-2-Clause, text below |
| `core/launch/builder.go` | [syaniclauncher/minecraft-lib-golang](https://github.com/syaniclauncher/minecraft-lib-golang) `mcl/command.go` lines 24–232, commit `bcfeaa3584e414a915d9d3fc7f6a8641aa6fc04e` (reuse checklist items A3, B14) | BSD-2-Clause, text below |
| `core/meta/upstream_python_test.go`, `core/meta/testdata/upstream_python/` | [JakobDev/minecraft-launcher-lib](https://github.com/JakobDev/minecraft-launcher-lib) `tests/data/versions/` (`test1`, `test2`, `inherit`, `natives`, `inherit-natives`) and `tests/test_command.py`, `tests/test_natives.py`, commit `2eec8cd` | BSD-2-Clause, text below |

### minecraft-lib-golang

```
BSD 2-Clause License

Copyright (c) 2026, Syanic Launcher

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

1. Redistributions of source code must retain the above copyright notice, this
   list of conditions and the following disclaimer.

2. Redistributions in binary form must reproduce the above copyright notice,
   this list of conditions and the following disclaimer in the documentation
   and/or other materials provided with the distribution.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE
FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL
DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR
SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER
CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY,
OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

### minecraft-launcher-lib

```
BSD 2-Clause License

Copyright (c) 2019-2025, JakobDev
All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

* Redistributions of source code must retain the above copyright notice, this
  list of conditions and the following disclaimer.

* Redistributions in binary form must reproduce the above copyright notice,
  this list of conditions and the following disclaimer in the documentation
  and/or other materials provided with the distribution.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE
FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL
DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR
SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER
CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY,
OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

## 2. Go modules linked into the MineGo app

Checked with `go list -deps ./cmd/minego` for every desktop target on
2026-12-24 (versions from `go.mod`). Binary releases must ship these licence
texts; the release task (docs/ROADMAP.md #12) bundles them from the module
cache.

| Module | Version | Licence | Linked on |
|---|---|---|---|
| Go standard library and runtime | go1.27.4 | BSD-3-Clause (The Go Authors) | all |
| github.com/egoist/mygo | v1.0.0-beta.15 | MIT | all |
| github.com/ebitengine/purego | v0.11.1 | Apache-2.0 | all |
| github.com/go-text/typesetting | v0.3.5 | Unlicense or BSD-3-Clause | all |
| golang.org/x/text | v0.43.0 | BSD-3-Clause | all |
| golang.org/x/image | v0.46.0 | BSD-3-Clause | all |

The other modules in `go.mod` are dependencies of the MyGo command-line tool
(`tool github.com/egoist/mygo/cmd/mygo`): they build and package the app on a
developer's machine and are not part of the MineGo binary.

## 3. Linux AppImage runtime

MyGo beta.15 embeds the upstream [AppImage type2-runtime 20251108](https://github.com/AppImage/type2-runtime/tree/20251108) x86_64 runtime, authenticated by MyGo's pinned SHA-256. Its MIT notice and licence texts for its static libraries are shipped in `third-party-licenses` (see `release/linux-licenses`). Corresponding source and build instructions: [runtime source](https://github.com/AppImage/type2-runtime/tree/20251108), [build recipes](https://github.com/AppImage/type2-runtime/blob/20251108/BUILD.md), [libfuse 3.15.0 and squashfuse 0.5.2 build recipe](https://github.com/AppImage/type2-runtime/blob/20251108/scripts/common/install-dependencies.sh). The upstream runtime is unmodified. GTK and libsecret are system libraries, not bundled. Windows and macOS packaging is unchanged.

## 4. Projects consulted but not copied

Other launchers (HMCL, PCL and others) were studied for behaviour only; no
code from them is included (AGENTS.md §7, ADR 0003).
