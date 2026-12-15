# Third-party notices

Natcatty Native is a modified version of
[Netcatty](https://github.com/binaricat/Netcatty) and is distributed under
GPL-3.0-or-later. The application's own license and modification notice are in
`LICENSE` and `NOTICE`. This file lists every third-party component that the
current desktop distribution includes, the license each component uses, and the
copyright notices and provenance evidence gathered so far. This file was
corrected by an agent for ticket 15. It is not legal advice.

The corresponding source for a release is this repository at the release tag
(for example <https://github.com/mslxl/natcatty/tree/v0.1.0>); build
instructions are in `docs/packaging.md`. The app never downloads code at
runtime: the listed Go modules are compiled in, and the listed client binaries
and native libraries are packaged with the app.

**This file is engineering work, not legal advice. The open items are listed at
the end and in `docs/audit/mosh-provenance.md`.**

## Natcatty and upstream Netcatty

- Component: Natcatty Native (this fork) and the upstream
  [binaricat/Netcatty](https://github.com/binaricat/Netcatty) work it modifies
- License: GNU General Public License, version 3 or later (GPL-3.0-or-later)
- Full text: [`LICENSE`](../LICENSE)
- Modification notice and copyright statement: [`NOTICE`](../NOTICE)
- Upstream source: <https://github.com/binaricat/Netcatty>
- Upstream metadata identified `binaricat` as the package author and declared
  `GPL-3.0-or-later`; copyright in upstream contributions remains with the
  respective authors

## MyGo and its bundled native libraries

- Component: MyGo, the Go desktop UI framework
- Version: the `github.com/egoist/mygo` version pinned in `go.mod`
- Source: <https://github.com/egoist/mygo>
- License: MIT
- Copyright: Copyright (c) 2026 MyGo contributors
- Full text: [MIT license](#mit-license)

MyGo is compiled into the application and also packages these native or
embedded components:

- **Windows Terminal winconpty passthrough pair** (`resources/winconpty/conpty.dll`
  and `OpenConsole.exe`), from the Windows Terminal project, ProductName
  "Windows Terminal", FileVersion 1.24.2607.10001. License: MIT. The pair is
  used only on Windows to preserve Kitty, Sixel and iTerm2 inline-image VT
  sequences through ConPTY.
- **libghostty-vt**, the terminal emulator library used by MyGo's terminal
  plugin. Source: <https://github.com/ghostty-org/ghostty/tree/befcdfd2c3a1cb24d9ec886e93c95b2b5daa7028>.
  License: MIT. Copyright (c) 2024 Mitchell Hashimoto, Ghostty contributors.
  Full text: [MIT license](#mit-license).
- **MyGo shader support** (`internal/shader`), derived from Ebiten's shader
  package. License: Apache-2.0. Copyright 2020 The Ebiten Authors. Full text:
  [Apache License 2.0](#apache-license-20).
- MyGo's `plugins/sqlite` native SQLite library is **not** part of this app's
  dependency graph and is not distributed with it; Natcatty uses the pure-Go
  `github.com/glebarez/sqlite` and `modernc.org/sqlite` stack instead.

## Go modules compiled into the desktop binary

The following modules are selected by `go.mod`/`go.sum` and linked into the
Natcatty executable on every desktop target. The version column is the version
resolved for the current module graph; a release must regenerate this table
whenever `go.mod` changes. The copyright notices below are those carried by
each module's own `LICENSE` file.

| Module | Version | License | Copyright notice |
| --- | --- | --- | --- |
| `github.com/BurntSushi/toml` | v1.6.0 | MIT | Copyright (c) 2013 TOML authors |
| `github.com/creack/pty` | v1.1.24 | MIT | Copyright (c) 2011 Keith Rarick |
| `github.com/dustin/go-humanize` | v1.0.1 | MIT | Copyright (c) 2005-2008 Dustin Sallings |
| `github.com/ebitengine/purego` | v0.11.1 | Apache-2.0 | Copyright The Ebitengine Authors (SPDX-FileCopyrightText in the source files) |
| `github.com/egoist/mygo` | pinned in `go.mod` | MIT | Copyright (c) 2026 MyGo contributors |
| `github.com/gen2brain/webp` | v0.6.4 | MIT | Copyright (c) 2024 gen2brain |
| `github.com/glebarez/go-sqlite` | v1.23.0 | BSD-3-Clause | Copyright (c) 2017 The Sqlite Authors. All rights reserved. |
| `github.com/glebarez/sqlite` | v1.11.0 | MIT | Copyright (c) 2013-NOW Jinzhu |
| `github.com/go-text/typesetting` | v0.3.5 | BSD-3-Clause (dual-licensed Unlicense OR BSD-3-Clause; this distribution relies on BSD-3-Clause) | Copyright 2021 The go-text authors |
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause | Copyright (c) 2009,2014 Google Inc. All rights reserved. |
| `github.com/jinzhu/inflection` | v1.0.0 | MIT | Copyright (c) 2015 - Jinzhu |
| `github.com/jinzhu/now` | v1.1.5 | MIT | Copyright (c) 2013-NOW Jinzhu |
| `github.com/kayrus/putty` | v1.0.5 | Apache-2.0 | Copyright kayrus and the putty package contributors (the package LICENSE carries the Apache-2.0 text without a copyright line) |
| `github.com/kr/fs` | v0.1.0 | BSD-3-Clause | Copyright (c) 2012 The Go Authors. All rights reserved. |
| `github.com/MoeForge/moejs` | v0.1.1 | Apache-2.0 | Copyright the moejs contributors (the module's Apache-2.0 LICENSE has no copyright line) |
| `github.com/MoeForge/moego` | v0.1.0-alpha.3 | MIT | Copyright (c) 2026 Calcium-Ion |
| `github.com/makiuchi-d/gozxing` | v0.1.1 | MIT | Copyright (c) 2018 Daisuke MAKIUCHI (MakKi; makki_d) |
| `github.com/mattn/go-isatty` | v0.0.24 | MIT (Expat) | Copyright (c) Yasuhiro MATSUMOTO <mattn.jp@gmail.com> |
| `github.com/ncruces/go-strftime` | v1.0.0 | MIT | Copyright (c) 2022 Nuno Cruces |
| `github.com/pkg/sftp` | v1.13.12 | BSD-2-Clause | Copyright (c) 2013, Dave Cheney |
| `github.com/remyoudompheng/bigfft` | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause | Copyright (c) 2012 The Go Authors. All rights reserved. |
| `github.com/tetratelabs/wazero` | v1.12.0 | Apache-2.0 | Copyright 2020-2023 wazero authors |
| `golang.org/x/crypto` | v0.59.0 | BSD-3-Clause | Copyright 2009 The Go Authors. |
| `golang.org/x/image` | v0.48.0 | BSD-3-Clause | Copyright 2009 The Go Authors. |
| `golang.org/x/sys` | v0.50.0 | BSD-3-Clause | Copyright 2009 The Go Authors. |
| `golang.org/x/text` | v0.44.0 | BSD-3-Clause | Copyright 2009 The Go Authors. |
| `golang.org/x/xerrors` | v0.0.0-20200804184101-5ec99f83aff1 | BSD-3-Clause | Copyright (c) 2019 The Go Authors. All rights reserved. |
| `google.golang.org/protobuf` | v1.36.12 | BSD-3-Clause | Copyright (c) 2018 The Go Authors. All rights reserved. |
| `gorm.io/gorm` | v1.31.2 | MIT | Copyright (c) 2013-present Jinzhu |
| `modernc.org/libc` | v1.74.1 | BSD-3-Clause | Copyright (c) 2017 The Libc Authors. All rights reserved.; portions Copyright (c) 2009 The Go Authors. All rights reserved. |
| `modernc.org/mathutil` | v1.7.1 | BSD-3-Clause | Copyright (c) 2014 The mathutil Authors. All rights reserved.; bundled mersenne code Copyright (c) 2014 The mersenne Authors. All rights reserved. |
| `modernc.org/memory` | v1.11.0 | BSD-3-Clause | Copyright (c) 2017 The Memory Authors. All rights reserved.; portions Copyright (c) 2009 The Go Authors. All rights reserved.; mmap-go portion Copyright (c) 2011, Evan Shaw <edsrzf@gmail.com> |
| `modernc.org/sqlite` | v1.55.0 | BSD-3-Clause | Copyright (c) 2017 The Sqlite Authors. All rights reserved. |

`github.com/gen2brain/webp` embeds libwebp 1.6.0 compiled to WebAssembly and
transpiled to Go; libwebp is BSD-3-Clause, Copyright (c) 2010 Google Inc.
(see [BSD 3-Clause license](#bsd-3-clause-license)). Every Natcatty build
selects the module's pure-Go decoder with `-tags nodynamic` instead of loading
a system libwebp. The decoder adds about 2.5 MB to a stripped binary.

`github.com/google/go-cmp` is an indirect requirement because the protobuf
module's tests import it; no Natcatty package imports it and it is not linked
into the distribution.

### Build-tool modules

`tool github.com/egoist/mygo/cmd/mygo` builds the MyGo CLI that generates the
locale accessors and packages releases. The modules below are in the `go.mod`
module graph because of that tool; the application does not import them and
they are not linked into any distributed binary.

| Module | Version | License | Copyright notice |
| --- | --- | --- | --- |
| `go.digitalxero.dev/rpm` | v0.3.4 | MIT | Copyright (c) 2026 Dj Gilcrease |
| `github.com/ProtonMail/go-crypto` | v1.4.1 | BSD-3-Clause | Copyright (c) 2009 The Go Authors. All rights reserved. |
| `github.com/cloudflare/circl` | v1.6.3 | BSD-3-Clause | Copyright (c) 2019 Cloudflare. All rights reserved. |
| `github.com/ulikunitz/xz` | v0.5.16 | BSD-3-Clause | Copyright (c) 2014-2022 Ulrich Kunitz. All rights reserved. |

## Network Provider dependency baseline

The in-process Tailscale and WireGuard network providers link the modules below
through `adapters/tailscale` and `adapters/wireguard`. They are in the `go.mod`
module graph, and the minimal import probe in `internal/netprobe` compiles the
packages the adapters use under `CGO_ENABLED=0` on every supported target. The
pinned graph is listed here so every linked module is auditable; upgrading
either provider dependency follows the audit requirements recorded in `go.mod`.

| Module | Version | License | Copyright notice |
| --- | --- | --- | --- |
| `filippo.io/edwards25519` | v1.2.0 | BSD-3-Clause | Copyright (c) 2009 The Go Authors. All rights reserved. |
| `github.com/akutz/memconn` | v0.1.0 | Apache-2.0 | Copyright akutz/memconn contributors (the Apache-2.0 LICENSE has no copyright line) |
| `github.com/alexbrainman/sspi` | v0.0.0-20250919150558-7d374ff0d59e | BSD-3-Clause | Copyright (c) 2012 The Go Authors. All rights reserved. |
| `github.com/coder/websocket` | v1.8.15 | ISC | Copyright (c) 2025 Coder |
| `github.com/creachadair/msync` | v0.10.1 | BSD-3-Clause | Copyright (C) 2022, Michael J. Fromberger |
| `github.com/dblohm7/wingoes` | v0.0.0-20260526185140-fb298caac7ca | BSD-3-Clause | Copyright (c) 2022, Tailscale Inc. |
| `github.com/fxamacker/cbor/v2` | v2.9.3 | MIT | Copyright (c) 2019-present Faye Amacker |
| `github.com/gaissmai/bart` | v0.29.0 | MIT | Copyright (c) 2026 Karl Gaissmaier |
| `github.com/go-json-experiment/json` | v0.0.0-20260820222146-c27c302e5fc3 | BSD-3-Clause | Copyright (c) 2020 The Go Authors. All rights reserved. |
| `github.com/godbus/dbus/v5` | v5.2.2 | BSD-2-Clause | Copyright (c) 2013, Georg Reinke, Google |
| `github.com/golang/groupcache` | v0.0.0-20241129210726-2c02b8208cf8 | Apache-2.0 | Copyright the groupcache authors (the Apache-2.0 LICENSE has no copyright line) |
| `github.com/google/btree` | v1.1.3 | Apache-2.0 | Copyright the btree authors (the Apache-2.0 LICENSE has no copyright line) |
| `github.com/google/go-cmp` | v0.7.0 | BSD-3-Clause | Copyright (c) 2017 The Go Authors. All rights reserved. |
| `github.com/hdevalence/ed25519consensus` | v0.2.0 | BSD-3-Clause | Copyright (c) 2009 The Go Authors. All rights reserved.; Copyright (c) 2020 Henry de Valence. All rights reserved. |
| `github.com/huin/goupnp` | v1.3.0 | BSD-2-Clause | Copyright (c) 2013, John Beisley |
| `github.com/jsimonetti/rtnetlink` | v1.4.2 | MIT | Copyright (C) 2016 Jeroen Simonetti |
| `github.com/klauspost/compress` | v1.20.2 | BSD-3-Clause (bundled components also carry Apache-2.0 and MIT notices) | Copyright (c) 2012 The Go Authors. All rights reserved.; Copyright (c) 2019 Klaus Post. All rights reserved. |
| `github.com/mdlayher/netlink` | v1.11.2 | MIT | Copyright (C) 2016-2026 Matt Layher |
| `github.com/mdlayher/socket` | v0.7.0 | MIT | Copyright (C) 2021 Matt Layher |
| `github.com/mitchellh/go-ps` | v1.0.0 | MIT | Copyright (c) 2014 Mitchell Hashimoto |
| `github.com/pires/go-proxyproto` | v0.15.0 | Apache-2.0 | Copyright the go-proxyproto authors (the Apache-2.0 LICENSE has no copyright line) |
| `github.com/safchain/ethtool` | v0.7.0 | Apache-2.0 | Copyright the ethtool authors (the Apache-2.0 LICENSE has no copyright line) |
| `github.com/tailscale/certstore` | v0.1.1-0.20260409135935-3638fb84b77d | MIT | Copyright (c) 2017 Ben Toews. |
| `github.com/tailscale/go-winio` | v0.0.0-20231025203758-c4f33415bf55 | MIT | Copyright (c) 2015 Microsoft |
| `github.com/tailscale/hujson` | v0.0.0-20260727124030-b80ff77dac4f | BSD-3-Clause | Copyright (c) 2019 Tailscale Inc. All rights reserved. |
| `github.com/tailscale/peercred` | v0.0.0-20250107143737-35a0c7bd7edc | BSD-3-Clause | Copyright (c) 2021, Tailscale Inc. |
| `github.com/tailscale/web-client-prebuilt` | v0.0.0-20260917222731-e0ed2d0d0fea | BSD-3-Clause | Copyright (c) 2020 Tailscale Inc & AUTHORS. |
| `github.com/tailscale/wireguard-go` | v0.0.0-20261106233718-9e0ab45c16ca | MIT | Copyright (C) 2017-2023 WireGuard LLC. All Rights Reserved. |
| `github.com/x448/float16` | v0.8.4 | MIT | Copyright (c) 2019 Montgomery Edwards and Faye Amacker |
| `go4.org/mem` | v0.0.0-20240501181205-ae6ca9944745 | Apache-2.0 | Copyright the go4.org authors (the Apache-2.0 LICENSE has no copyright line) |
| `go4.org/netipx` | v0.0.0-20260823151212-3075585bcbeb | BSD-3-Clause | Copyright (c) 2020 The Inet.af AUTHORS. All rights reserved. |
| `golang.org/x/exp` | v0.0.0-20260908205506-85c1c2202aba | BSD-3-Clause | Copyright 2009 The Go Authors. |
| `golang.org/x/net` | v0.62.0 | BSD-3-Clause | Copyright 2009 The Go Authors. |
| `golang.org/x/oauth2` | v0.37.0 | BSD-3-Clause | Copyright 2009 The Go Authors. |
| `golang.org/x/sync` | v0.25.0 | BSD-3-Clause | Copyright 2009 The Go Authors. |
| `golang.org/x/term` | v0.48.0 | BSD-3-Clause | Copyright 2009 The Go Authors. |
| `golang.org/x/time` | v0.16.0 | BSD-3-Clause | Copyright 2009 The Go Authors. |
| `golang.zx2c4.com/wintun` | v0.0.0-20230126152724-0fa3db229ce2 | MIT | Copyright WireGuard LLC (the MIT LICENSE has no copyright line) |
| `golang.zx2c4.com/wireguard` | v0.0.0-20261024220952-b3bc704ef0ee | MIT | Copyright (C) 2017-2025 WireGuard LLC. All Rights Reserved. |
| `golang.zx2c4.com/wireguard/windows` | v1.0.1 | MIT | Copyright (C) 2018-2026 WireGuard LLC. All Rights Reserved. |
| `gvisor.dev/gvisor` | v0.0.0-20260915211658-a6f909f08a72 | Apache-2.0 | Copyright the gVisor authors (the Apache-2.0 LICENSE has no copyright line; the module carries an AUTHORS file) |
| `tailscale.com` | v1.104.7 | BSD-3-Clause | Copyright (c) 2020 Tailscale Inc & contributors. |

The pinned `tailscale.com` and `golang.zx2c4.com/wireguard` versions are
recorded in `go.mod` with their upgrade and audit requirements. The `replace`
directive for `golang.zx2c4.com/wireguard/tun/netstack` only selects the pinned
main module; it does not add or change a license.

Additional third-party portions embedded in those modules:

- **HarfBuzz** (bundled in `github.com/go-text/typesetting/harfbuzz`):
  MIT. Copyright (c) 2021 B. KUGLER; Copyright (c) 2010-2020 Google, Inc.;
  Copyright (c) 2018-2020 Ebrahim Byagowi; Copyright (c) 2019-2020 Facebook,
  Inc.; Copyright (c) 2012 Mozilla Foundation; Copyright (c) 2011 Codethink
  Limited. Full text: [MIT license](#mit-license).
- **Go standard library**: BSD-3-Clause. Copyright 2009 The Go Authors. Full
  text: [BSD 3-Clause license](#bsd-3-clause-license).
- **modernc.org/mathutil bundled `mersenne`**: BSD-3-Clause. Copyright (c)
  2014 The mersenne Authors. Full text:
  [BSD 3-Clause license](#bsd-3-clause-license).
- **modernc.org/memory bundled `mmap-go`**: BSD-3-Clause. Copyright (c) 2011,
  Evan Shaw <edsrzf@gmail.com>. Full text:
  [BSD 3-Clause license](#bsd-3-clause-license).

## In-process Mosh client

- Component: the Go Mosh client in `adapters/mosh` and `internal/mosh`; the
  terminal model under `internal/mosh/terminal` is a port of stock mosh 1.4.0
  (parser, emulator, framebuffer, dispatcher, display, user input, and terminal
  overlays)
- Upstream terminal model: stock mosh 1.4.0 `src/terminal/`,
  `src/statesync/completeterminal.cc`, and `src/frontend/terminaloverlay.cc`
- Source:
  <https://github.com/mobile-shell/mosh/releases/download/mosh-1.4.0/mosh-1.4.0.tar.gz>
- SHA-256:
  `872e4b134e5df29c8933dff12350785054d2fd2839b5ae6b5587b14db1465ddd`
- Copyright: Copyright (C) 2012 Keith Winstein and mosh contributors
- License: GPL-3.0-or-later (full text: [`LICENSE`](../LICENSE))
- Shipped notice: [`internal/mosh/NOTICE`](../internal/mosh/NOTICE)
- Parity harness and recorded image/source provenance:
  `internal/mosh/terminal/testdata/parity/harness/README.md`

The Go port is distributed under the app's GPL-3.0-or-later license. The parity
harness downloads and builds the pinned stock source only inside a Docker image
at test time; no stock mosh source or binary is committed or shipped with the
application. Natcatty does not bundle, ship, or launch a separate `mosh-client`
binary: every Mosh Session uses this in-process client.

**mosh-go OCB3 adaptation.** The OCB3 implementation in `internal/mosh/ocb.go`
is adapted from [`unixshells/mosh-go`](https://github.com/unixshells/mosh-go)
at commit `0284bd652aab3dfff5b0b74945c23901d7537b61` (tag `v0.5.2`),
Copyright (c) 2026 Unix Shells, under the MIT license. The wire framing,
protobuf field numbers, fragment handling, and SSP behavior were implemented
against the mosh project's protocol and source code, with mosh-go as a
reference. The MIT notice travels with the source at
[`internal/mosh/NOTICE`](../internal/mosh/NOTICE); the [MIT text](#mit-license)
below applies to the adapted portions.

## EternalTerminal client (in-process, vendored et-go)

- Component: the pure-Go EternalTerminal client forked from
  [`tphakala/et-go`](https://github.com/tphakala/et-go)
- No separate `et` binary is bundled or launched; every EternalTerminal
  Session uses this in-process client.
- Upstream commit: `bc33dd76b558418bc1079ba27c8c477b8145eea5`
  (`ci: bump golangci-lint to v2.15.0`)
- License: Apache License 2.0
- Copyright: Copyright 2026 Tomi P. Hakala
- Vendored path: `adapters/et/internal/etgo`
- Local documents: `adapters/et/internal/etgo/LICENSE`,
  `adapters/et/internal/etgo/NOTICE`, and
  `adapters/et/internal/etgo/PROVENANCE.md`. The provenance file lists every
  copied package and each modification from upstream.
- Modifications: Go import paths rewritten to this module, Apache-2.0 SPDX
  headers added, the console package reduced to the portable `Size` type, and
  the upstream subprocess SSH bootstrap replaced by a command builder that
  runs `etterminal` through `connection.Manager`. `etcp` and `seal` are
  extended locally for EternalTerminal 7.1.1 challenge authentication, reset
  recovery, RETRY_LATER handling, epoch rekey, and displacement detection; see
  `PROVENANCE.md`.
- The protocol buffer definitions under `protocol/proto` are copied from
  [EternalTerminal](https://github.com/MisterTea/EternalTerminal) at tag
  `et-v7.1.1`, commit `a8318ca4598756ca3c5f4711cce12a65faeff57d`.
  Copyright Jason Gauci and contributors, Apache License 2.0
- Full text: [Apache License 2.0](#apache-license-20)
- Attribution follows the vendored tree's `PROVENANCE.md`.

## Bundled terminal font (Maple Mono NF)

- Component: Maple Mono NF (`MapleMono-NF.zip`, release `v7.9`), unmodified
  Regular, Bold, Italic, and BoldItalic TrueType font files bundled as
  standalone resource files under `resources/fonts/maple-mono-nf/` and
  registered at runtime as the default terminal font
- Source: <https://github.com/subframe7536/maple-font/releases/download/v7.9/MapleMono-NF.zip>
- Upstream archive SHA-256:
  `59098b87c895d871635d37680e88000ae2b2b25b55428195b228ec589e35fb89`
- Shipped files and SHA-256 checksums:
  - `resources/fonts/maple-mono-nf/MapleMono-NF-Regular.ttf`:
    `dbf160ce96358056a47777e95a50af208b438312787cf20917ce2321066de8e5`
  - `resources/fonts/maple-mono-nf/MapleMono-NF-Bold.ttf`:
    `cf6fb13160424257ea764a5deb1d55116c9ab5c347cb69c6be2576b44dc3d544`
  - `resources/fonts/maple-mono-nf/MapleMono-NF-Italic.ttf`:
    `f20012da3a738ff070292aae453b5f7b47de3992451a581cd4ba6f7fed7b9785`
  - `resources/fonts/maple-mono-nf/MapleMono-NF-BoldItalic.ttf`:
    `97a40e0a25c8adb2c9e29d755a127b7fae989debf40e9f62ca3e393b1de2d429`
  - `resources/fonts/maple-mono-nf/LICENSE.txt`:
    `eb2d28d2e565a0757e3d64e34ebb452e75a0cad87c0ab3faf4e08ba7596de902`
- Copyright: Copyright 2022 The Maple Mono Project Authors
  (<https://github.com/subframe7536/maple-font>)
- License: SIL Open Font License, Version 1.1 (`OFL-1.1`). The unmodified
  upstream license file ships at `resources/fonts/maple-mono-nf/LICENSE.txt`
  and is reproduced in full below under
  [SIL Open Font License 1.1](#sil-open-font-license-11). The font files are
  aggregated as separate resource files alongside Natcatty's GPL-3.0-or-later
  executable and remain licensed under OFL-1.1.
- Nerd Fonts glyphs: Maple Mono NF `v7.9` embeds Nerd Fonts `v3.4.0` icon
  glyphs (<https://github.com/ryanoasis/nerd-fonts>, patcher and tooling under
  the [MIT license](#mit-license); aggregated upstream icon glyph licenses are
  cataloged in
  <https://github.com/ryanoasis/nerd-fonts/blob/master/license-audit.md>).

## Platform components that are not distributed

Natcatty uses the operating system's webview (WKWebView on macOS, WebView2 on
Windows, WebKitGTK on Linux) and the system font collection for UI text and CJK
fallback. Those OS components are provided by the operating system and are not
copied into Natcatty's artifacts. The `.deb` does not depend on or bundle a CJK
font.

<!-- BEGIN NOTE PLUGIN WEB UI -->
## Note plugin web UI

The Notes WebView bundle is built offline from the exact lockfile in
`plugins/notes/web/package-lock.json`. It ships no Node runtime, no CDN
fallback, and no Vditor emoji image set. Vditor is patched at build time in
`plugins/notes/web/build/vditor-patch.ts`. The vendoring step removes Lute's
default emoji-image CDN literal and the editor disables Lute emoji rendering;
Lute's Markdown logic is otherwise unchanged.
The first-party Note engine module `github.com/mslxl/natcatty/plugins/notes`
is part of Natcatty itself and is licensed under GPL-3.0-or-later.
The self-contained copy of this notice and its license texts is under
`plugins/notes/ui/licenses/`.

| Component | Version | License | Copyright | Source |
| --- | --- | --- | --- | --- |
| vditor | 4.0.1 | MIT | Copyright (c) 2020-present Vanessa219 and contributors | https://github.com/Vanessa219/vditor |
| lute | 1.7.6 | MulanPSL-2.0 | Copyright (c) 2019-present, b3log.org | https://github.com/88250/lute |
| go-runtime | 1.21.13 | BSD-3-Clause | Copyright (c) 2009 The Go Authors | https://go.dev/ |
| chroma | 0.10.0 | MIT | Copyright (c) 2013-2024 Alec Thomas and contributors | https://github.com/alecthomas/chroma |
| gopherjs | 1.17.2 | BSD-2-Clause | Copyright (c) 2013-2024 The GopherJS Authors | https://github.com/gopherjs/gopherjs |
| golang.org/x/text | 0.7.0 | BSD-3-Clause | Copyright (c) 2009 The Go Authors | https://pkg.go.dev/golang.org/x/text |
| regexp2 | 1.8.1 | MIT | Copyright (c) 2018-2024 The regexp2 Authors | https://github.com/dlclark/regexp2 |
| katex | 0.16.9 | MIT | Copyright (c) 2013-2020 Khan Academy and other contributors | https://github.com/KaTeX/KaTeX |
| highlight.js | 11.7.0 | BSD-3-Clause | Copyright (c) 2006, Ivan Sagalaev | https://github.com/highlightjs/highlight.js |
| mermaid | 11.17.2 | MIT | Copyright (c) 2014-2024 Knut Sveidqvist and contributors | https://github.com/mermaid-js/mermaid |
| dompurify | 3.5.1 | Apache-2.0 | Copyright (c) 2015-2026 Cure53 and other contributors | https://github.com/cure53/DOMPurify |
| svelte | 5.61.1 | MIT | Copyright (c) 2016-2025 Svelte contributors | https://github.com/sveltejs/svelte |
| vite | 7.3.8 | MIT | Copyright (c) 2019-present Evan You & Vite contributors | https://github.com/vitejs/vite |
| ant-design-icons | bundled-by-vditor | MIT | Copyright (c) Ant Design contributors | https://github.com/ant-design/ant-design-icons |

### Mermaid runtime dependency graph

The browser bundle is rebuilt from Mermaid 11.17.2 and this exact lockfile
graph. Its internal math renderer is disabled by the generated wrapper. Every
listed package has a matching package license copy under
`plugins/notes/ui/licenses/packages/`.

| Package | Version | License |
| --- | --- | --- |
| `@antfu/install-pkg` | 2.1.0 | MIT |
| `@braintree/sanitize-url` | 7.1.2 | MIT |
| `@chevrotain/types` | 11.1.2 | Apache-2.0 |
| `@iconify/types` | 2.0.0 | MIT |
| `@iconify/utils` | 3.1.8 | MIT |
| `@mermaid-js/parser` | 1.2.1 | MIT |
| `@types/d3` | 7.4.3 | MIT |
| `@types/d3-array` | 3.2.2 | MIT |
| `@types/d3-axis` | 3.0.6 | MIT |
| `@types/d3-brush` | 3.0.6 | MIT |
| `@types/d3-chord` | 3.0.6 | MIT |
| `@types/d3-color` | 3.1.3 | MIT |
| `@types/d3-contour` | 3.0.6 | MIT |
| `@types/d3-delaunay` | 6.0.4 | MIT |
| `@types/d3-dispatch` | 3.0.7 | MIT |
| `@types/d3-drag` | 3.0.7 | MIT |
| `@types/d3-dsv` | 3.0.7 | MIT |
| `@types/d3-ease` | 3.0.2 | MIT |
| `@types/d3-fetch` | 3.0.7 | MIT |
| `@types/d3-force` | 3.0.10 | MIT |
| `@types/d3-format` | 3.0.4 | MIT |
| `@types/d3-geo` | 3.1.1 | MIT |
| `@types/d3-hierarchy` | 3.1.7 | MIT |
| `@types/d3-interpolate` | 3.0.4 | MIT |
| `@types/d3-path` | 3.1.1 | MIT |
| `@types/d3-polygon` | 3.0.2 | MIT |
| `@types/d3-quadtree` | 3.0.6 | MIT |
| `@types/d3-random` | 3.0.4 | MIT |
| `@types/d3-scale` | 4.0.9 | MIT |
| `@types/d3-scale-chromatic` | 3.1.0 | MIT |
| `@types/d3-selection` | 3.0.14 | MIT |
| `@types/d3-shape` | 3.2.0 | MIT |
| `@types/d3-time` | 3.0.4 | MIT |
| `@types/d3-time-format` | 4.0.3 | MIT |
| `@types/d3-timer` | 3.0.2 | MIT |
| `@types/d3-transition` | 3.0.9 | MIT |
| `@types/d3-zoom` | 3.0.9 | MIT |
| `@types/geojson` | 7946.0.16 | MIT |
| `@upsetjs/venn.js` | 2.0.0 | MIT |
| `commander` | 7.2.0 | MIT |
| `cose-base` | 1.0.3 | MIT |
| `cytoscape` | 3.35.1 | MIT |
| `cytoscape-cose-bilkent` | 4.1.0 | MIT |
| `cytoscape-fcose` | 2.2.0 | MIT |
| `cose-base` | 2.2.0 | MIT |
| `layout-base` | 2.0.1 | MIT |
| `d3` | 7.9.2 | ISC |
| `d3-array` | 3.2.5 | ISC |
| `d3-axis` | 3.0.1 | ISC |
| `d3-brush` | 3.0.1 | ISC |
| `d3-chord` | 3.0.2 | ISC |
| `d3-color` | 3.1.1 | ISC |
| `d3-contour` | 4.0.3 | ISC |
| `d3-delaunay` | 6.0.6 | ISC |
| `d3-dispatch` | 3.0.2 | ISC |
| `d3-drag` | 3.0.1 | ISC |
| `d3-dsv` | 3.0.2 | ISC |
| `d3-ease` | 3.0.2 | BSD-3-Clause |
| `d3-fetch` | 3.0.2 | ISC |
| `d3-force` | 3.0.1 | ISC |
| `d3-format` | 3.1.3 | ISC |
| `d3-geo` | 3.1.2 | ISC |
| `d3-hierarchy` | 3.1.3 | ISC |
| `d3-interpolate` | 3.0.2 | ISC |
| `d3-path` | 3.1.1 | ISC |
| `d3-polygon` | 3.0.2 | ISC |
| `d3-quadtree` | 3.0.2 | ISC |
| `d3-random` | 3.0.2 | ISC |
| `d3-sankey` | 0.12.3 | BSD-3-Clause |
| `d3-array` | 2.12.1 | BSD-3-Clause |
| `d3-path` | 1.0.9 | BSD-3-Clause |
| `d3-shape` | 1.3.7 | BSD-3-Clause |
| `internmap` | 1.0.1 | ISC |
| `d3-scale` | 4.0.3 | ISC |
| `d3-scale-chromatic` | 3.1.1 | ISC |
| `d3-selection` | 3.0.1 | ISC |
| `d3-shape` | 3.2.1 | ISC |
| `d3-time` | 3.1.1 | ISC |
| `d3-time-format` | 4.1.1 | ISC |
| `d3-timer` | 3.0.2 | ISC |
| `d3-transition` | 3.0.2 | ISC |
| `d3-zoom` | 3.0.1 | ISC |
| `dagre-d3-es` | 7.0.14 | MIT |
| `dayjs` | 1.11.23 | MIT |
| `delaunator` | 5.1.0 | ISC |
| `dompurify` | 3.5.1 | (MPL-2.0 OR Apache-2.0) |
| `es-toolkit` | 1.54.0 | MIT |
| `fastdom` | 1.0.12 | MIT |
| `hachure-fill` | 0.5.2 | MIT |
| `iconv-lite` | 0.6.3 | MIT |
| `import-meta-resolve` | 4.2.0 | MIT |
| `internmap` | 2.0.3 | ISC |
| `katex` | 0.16.47 | MIT |
| `commander` | 8.3.0 | MIT |
| `khroma` | 2.1.0 | see package license |
| `layout-base` | 1.0.2 | MIT |
| `lodash-es` | 4.18.1 | MIT |
| `marked` | 16.4.2 | MIT |
| `mermaid` | 11.17.2 | MIT |
| `package-manager-detector` | 1.10.0 | MIT |
| `path-data-parser` | 0.1.0 | MIT |
| `points-on-curve` | 0.2.0 | MIT |
| `points-on-path` | 0.2.1 | MIT |
| `robust-predicates` | 3.0.3 | Unlicense |
| `roughjs` | 4.6.6 | MIT |
| `rw` | 1.3.3 | BSD-3-Clause |
| `safer-buffer` | 2.1.2 | MIT |
| `strictdom` | 1.0.1 | MIT |
| `stylis` | 4.4.0 | MIT |
| `tinyexec` | 1.5.1 | MIT |
| `ts-dedent` | 2.3.0 | MIT |
| `uuid` | 14.0.3 | MIT |

### Mulan PSL v2

Lute 1.7.6 is Copyright (c) 2019-present, b3log.org and is licensed under the
Mulan PSL v2. The full bilingual license text follows.

```text
Mulan Permissive Software License, Version 2
================================================

木兰宽松许可证, 第2版
木兰宽松许可证， 第2版
2020年1月 http://license.coscl.org.cn/MulanPSL2
您对“软件”的复制、使用、修改及分发受木兰宽松许可证，第2版（“本许可证”）的如下条款的约束：
0.   定义
“软件” 是指由“贡献”构成的许可在“本许可证”下的程序和相关文档的集合。
“贡献” 是指由任一“贡献者”许可在“本许可证”下的受版权法保护的作品。
“贡献者” 是指将受版权法保护的作品许可在“本许可证”下的自然人或“法人实体”。
“法人实体” 是指提交贡献的机构及其“关联实体”。
“关联实体” 是指，对“本许可证”下的行为方而言，控制、受控制或与其共同受控制的机构，此处的控制是指有受控方或共同受控方至少50%直接或间接的投票权、资金或其他有价证券。
1.   授予版权许可
每个“贡献者”根据“本许可证”授予您永久性的、全球性的、免费的、非独占的、不可撤销的版权许可，您可以复制、使用、修改、分发其“贡献”，不论修改与否。
2.   授予专利许可
每个“贡献者”根据“本许可证”授予您永久性的、全球性的、免费的、非独占的、不可撤销的（根据本条规定撤销除外）专利许可，供您制造、委托制造、使用、许诺销售、销售、进口其“贡献”或以其他方式转移其“贡献”。前述专利许可仅限于“贡献者”现在或将来拥有或控制的其“贡献”本身或其“贡献”与许可“贡献”时的“软件”结合而将必然会侵犯的专利权利要求，不包括对“贡献”的修改或包含“贡献”的其他结合。如果您或您的“关联实体”直接或间接地，就“软件”或其中的“贡献”对任何人发起专利侵权诉讼（包括反诉或交叉诉讼）或其他专利维权行动，指控其侵犯专利权，则“本许可证”授予您对“软件”的专利许可自您提起诉讼或发起维权行动之日终止。
3.   无商标许可
“本许可证”不提供对“贡献者”的商品名称、商标、服务标志或产品名称的商标许可，但您为满足第4条规定的声明义务而必须使用除外。
4.   分发限制
您可以在任何媒介中将“软件”以源程序形式或可执行形式重新分发，不论修改与否，但您必须向接收者提供“本许可证”的副本，并保留“软件”中的版权、商标、专利及免责声明。
5.   免责声明与责任限制
“软件”及其中的“贡献”在提供时不带任何明示或默示的担保。在任何情况下，“贡献者”或版权所有者不对任何人因使用“软件”或其中的“贡献”而引发的任何直接或间接损失承担责任，不论因何种原因导致或者基于何种法律理论,即使其曾被建议有此种损失的可能性。
6.   语言
“本许可证”以中英文双语表述，中英文版本具有同等法律效力。如果中英文版本存在任何冲突不一致，以中文版为准。
条款结束
如何将木兰宽松许可证，第2版，应用到您的软件
如果您希望将木兰宽松许可证，第2版，应用到您的新软件，为了方便接收者查阅，建议您完成如下三步：
1， 请您补充如下声明中的空白，包括软件名、软件的首次发表年份以及您作为版权人的名字；
2， 请您在软件包的一级目录下创建以“LICENSE”为名的文件，将整个许可证文本放入该文件中；
3， 请将如下声明文本放入每个源文件的头部注释中。
Copyright (c) [Year] [name of copyright holder]
[Software Name] is licensed under Mulan PSL v2.
You can use this software according to the terms and conditions of the Mulan PSL v2.
You may obtain a copy of Mulan PSL v2 at:
         http://license.coscl.org.cn/MulanPSL2
THIS SOFTWARE IS PROVIDED ON AN "AS IS" BASIS, WITHOUT WARRANTIES OF ANY KIND,
EITHER EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO NON-INFRINGEMENT,
MERCHANTABILITY OR FIT FOR A PARTICULAR PURPOSE.
See the Mulan PSL v2 for more details.


Mulan Permissive Software License，Version 2
Mulan Permissive Software License，Version 2 (Mulan PSL v2)
January 2020 http://license.coscl.org.cn/MulanPSL2
Your reproduction, use, modification and distribution of the Software shall be subject to Mulan PSL v2 (this License) with the following terms and conditions:
0. Definition
Software means the program and related documents which are licensed under this License and comprise all Contribution(s).
Contribution means the copyrightable work licensed by a particular Contributor under this License.
Contributor means the Individual or Legal Entity who licenses its copyrightable work under this License.
Legal Entity means the entity making a Contribution and all its Affiliates.
Affiliates means entities that control, are controlled by, or are under common control with the acting entity under this License, ‘control’ means direct or indirect ownership of at least fifty percent (50%) of the voting power, capital or other securities of controlled or commonly controlled entity.
1. Grant of Copyright License
Subject to the terms and conditions of this License, each Contributor hereby grants to you a perpetual, worldwide, royalty-free, non-exclusive, irrevocable copyright license to reproduce, use, modify, or distribute its Contribution, with modification or not.
2. Grant of Patent License
Subject to the terms and conditions of this License, each Contributor hereby grants to you a perpetual, worldwide, royalty-free, non-exclusive, irrevocable (except for revocation under this Section) patent license to make, have made, use, offer for sale, sell, import or otherwise transfer its Contribution, where such patent license is only limited to the patent claims owned or controlled by such Contributor now or in future which will be necessarily infringed by its Contribution alone, or by combination of the Contribution with the Software to which the Contribution was contributed. The patent license shall not apply to any modification of the Contribution, and any other combination which includes the Contribution. If you or your Affiliates directly or indirectly institute patent litigation (including a cross claim or counterclaim in a litigation) or other patent enforcement activities against any individual or entity by alleging that the Software or any Contribution in it infringes patents, then any patent license granted to you under this License for the Software shall terminate as of the date such litigation or activity is filed or taken.
3. No Trademark License
No trademark license is granted to use the trade names, trademarks, service marks, or product names of Contributor, except as required to fulfill notice requirements in section 4.
4. Distribution Restriction
You may distribute the Software in any medium with or without modification, whether in source or executable forms, provided that you provide recipients with a copy of this License and retain copyright, patent, trademark and disclaimer statements in the Software.
5. Disclaimer of Warranty and Limitation of Liability
THE SOFTWARE AND CONTRIBUTION IN IT ARE PROVIDED WITHOUT WARRANTIES OF ANY KIND, EITHER EXPRESS OR IMPLIED. IN NO EVENT SHALL ANY CONTRIBUTOR OR COPYRIGHT HOLDER BE LIABLE TO YOU FOR ANY DAMAGES, INCLUDING, BUT NOT LIMITED TO ANY DIRECT, OR INDIRECT, SPECIAL OR CONSEQUENTIAL DAMAGES ARISING FROM YOUR USE OR INABILITY TO USE THE SOFTWARE OR THE CONTRIBUTION IN IT, NO MATTER HOW IT’S CAUSED OR BASED ON WHICH LEGAL THEORY, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGES.
6. Language
THIS LICENSE IS WRITTEN IN BOTH CHINESE AND ENGLISH, AND THE CHINESE VERSION AND ENGLISH VERSION SHALL HAVE THE SAME LEGAL EFFECT. IN THE CASE OF DIVERGENCE BETWEEN THE CHINESE AND ENGLISH VERSIONS, THE CHINESE VERSION SHALL PREVAIL.
END OF THE TERMS AND CONDITIONS
How to Apply the Mulan Permissive Software License，Version 2 (Mulan PSL v2) to Your Software
To apply the Mulan PSL v2 to your work, for easy identification by recipients, you are suggested to complete following three steps:
Fill in the blanks in following statement, including insert your software name, the year of the first publication of your software, and your name identified as the copyright owner;

Create a file named "LICENSE" which contains the whole context of this License in the first directory of your software package;

Attach the statement to the appropriate annotated syntax at the beginning of each source file.

Copyright (c) [Year] [name of copyright holder]
[Software Name] is licensed under Mulan PSL v2.
You can use this software according to the terms and conditions of the Mulan PSL v2.
You may obtain a copy of Mulan PSL v2 at:
         http://license.coscl.org.cn/MulanPSL2
THIS SOFTWARE IS PROVIDED ON AN "AS IS" BASIS, WITHOUT WARRANTIES OF ANY KIND,
EITHER EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO NON-INFRINGEMENT,
MERCHANTABILITY OR FIT FOR A PARTICULAR PURPOSE.
See the Mulan PSL v2 for more details.
```

### Corresponding source

The repository tag supplies the Notes Svelte/Vite source, lockfile, Vditor
patch, vendoring script, and Mermaid wrapper. A release must also publish the
versioned `natcatty-<version>-sources.tar.gz` beside the application binary.
That bundle contains `source-manifest.json`, `source-recipes.json`,
`BUILD-RECIPE.md`, the Vditor patch, the vendoring and Mermaid build scripts,
the exact upstream archives for Vditor 4.0.1, Lute 1.7.6, Go 1.21.13,
GopherJS 1.17.2, KaTeX 0.16.9, Mermaid 11.17.2, highlight.js 11.7.0,
DOMPurify 3.5.1, Svelte 5.61.1, Vite 7.3.8, and the lockfile dependency graph
above, and the full third-party notices. The package copy of this notice and
its license texts is under `plugins/notes/ui/licenses/`.
<!-- END NOTE PLUGIN WEB UI -->

## License texts

### MIT license

MIT License

The copyright notice for each component is listed in the component sections above.

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

### BSD 3-Clause license

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.
   * Neither the name of Google LLC nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.

### BSD 2-Clause license

Redistribution and use in source and binary forms, with or without modification, are permitted provided that the following conditions are met:

 * Redistributions of source code must retain the above copyright notice, this list of conditions and the following disclaimer.
 * Redistributions in binary form must reproduce the above copyright notice, this list of conditions and the following disclaimer in the documentation and/or other materials provided with the distribution.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.

### ISC license

Permission to use, copy, modify, and/or distribute this software for any
purpose with or without fee is hereby granted, provided that the above
copyright notice and this permission notice appear in all copies.

THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES
WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR
ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN AN
ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT OF
OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.

### Apache License 2.0

                                 Apache License
                           Version 2.0, January 2004
                        http://www.apache.org/licenses/

   TERMS AND CONDITIONS FOR USE, REPRODUCTION, AND DISTRIBUTION

   1. Definitions.

      "License" shall mean the terms and conditions for use, reproduction,
      and distribution as defined by Sections 1 through 9 of this document.

      "Licensor" shall mean the copyright owner or entity authorized by
      the copyright owner that is granting the License.

      "Legal Entity" shall mean the union of the acting entity and all
      other entities that control, are controlled by, or are under common
      control with that entity. For the purposes of this definition,
      "control" means (i) the power, direct or indirect, to cause the
      direction or management of such entity, whether by contract or
      otherwise, or (ii) ownership of fifty percent (50%) or more of the
      outstanding shares, or (iii) beneficial ownership of such entity.

      "You" (or "Your") shall mean an individual or Legal Entity
      exercising permissions granted by this License.

      "Source" form shall mean the preferred form for making modifications,
      including but not limited to software source code, documentation
      source, and configuration files.

      "Object" form shall mean any form resulting from mechanical
      transformation or translation of a Source form, including but
      not limited to compiled object code, generated documentation,
      and conversions to other media types.

      "Work" shall mean the work of authorship, whether in Source or
      Object form, made available under the License, as indicated by a
      copyright notice that is included in or attached to the work
      (an example is provided in the Appendix below).

      "Derivative Works" shall mean any work, whether in Source or Object
      form, that is based on (or derived from) the Work and for which the
      editorial revisions, annotations, elaborations, or other modifications
      represent, as a whole, an original work of authorship. For the purposes
      of this License, Derivative Works shall not include works that remain
      separable from, or merely link (or bind by name) to the interfaces of,
      the Work and Derivative Works thereof.

      "Contribution" shall mean any work of authorship, including
      the original version of the Work and any modifications or additions
      to that Work or Derivative Works thereof, that is intentionally
      submitted to Licensor for inclusion in the Work by the copyright owner
      or by an individual or Legal Entity authorized to submit on behalf of
      the copyright owner. For the purposes of this definition, "submitted"
      means any form of electronic, verbal, or written communication sent
      to the Licensor or its representatives, including but not limited to
      communication on electronic mailing lists, source code control systems,
      and issue tracking systems that are managed by, or on behalf of, the
      Licensor for the purpose of discussing and improving the Work, but
      excluding communication that is conspicuously marked or otherwise
      designated in writing by the copyright owner as "Not a Contribution."

      "Contributor" shall mean Licensor and any individual or Legal Entity
      on behalf of whom a Contribution has been received by Licensor and
      subsequently incorporated within the Work.

   2. Grant of Copyright License. Subject to the terms and conditions of
      this License, each Contributor hereby grants to You a perpetual,
      worldwide, non-exclusive, no-charge, royalty-free, irrevocable
      copyright license to reproduce, prepare Derivative Works of,
      publicly display, publicly perform, sublicense, and distribute the
      Work and such Derivative Works in Source or Object form.

   3. Grant of Patent License. Subject to the terms and conditions of
      this License, each Contributor hereby grants to You a perpetual,
      worldwide, non-exclusive, no-charge, royalty-free, irrevocable
      (except as stated in this section) patent license to make, have made,
      use, offer to sell, sell, import, and otherwise transfer the Work,
      where such license applies only to those patent claims licensable
      by such Contributor that are necessarily infringed by their
      Contribution(s) alone or by combination of their Contribution(s)
      with the Work to which such Contribution(s) was submitted. If You
      institute patent litigation against any entity (including a
      cross-claim or counterclaim in a lawsuit) alleging that the Work
      or a Contribution incorporated within the Work constitutes direct
      or contributory patent infringement, then any patent licenses
      granted to You under this License for that Work shall terminate
      as of the date such litigation is filed.

   4. Redistribution. You may reproduce and distribute copies of the
      Work or Derivative Works thereof in any medium, with or without
      modifications, and in Source or Object form, provided that You
      meet the following conditions:

      (a) You must give any other recipients of the Work or
          Derivative Works a copy of this License; and

      (b) You must cause any modified files to carry prominent notices
          stating that You changed the files; and

      (c) You must retain, in the Source form of any Derivative Works
          that You distribute, all copyright, patent, trademark, and
          attribution notices from the Source form of the Work,
          excluding those notices that do not pertain to any part of
          the Derivative Works; and

      (d) If the Work includes a "NOTICE" text file as part of its
          distribution, then any Derivative Works that You distribute must
          include a readable copy of the attribution notices contained
          within such NOTICE file, excluding those notices that do not
          pertain to any part of the Derivative Works, in at least one
          of the following places: within a NOTICE text file distributed
          as part of the Derivative Works; within the Source form or
          documentation, if provided along with the Derivative Works; or,
          within a display generated by the Derivative Works, if and
          wherever such third-party notices normally appear. The contents
          of the NOTICE file are for informational purposes only and
          do not modify the License. You may add Your own attribution
          notices within Derivative Works that You distribute, alongside
          or as an addendum to the NOTICE text from the Work, provided
          that such additional attribution notices cannot be construed
          as modifying the License.

      You may add Your own copyright statement to Your modifications and
      may provide additional or different license terms and conditions
      for use, reproduction, or distribution of Your modifications, or
      for any such Derivative Works as a whole, provided Your use,
      reproduction, and distribution of the Work otherwise complies with
      the conditions stated in this License.

   5. Submission of Contributions. Unless You explicitly state otherwise,
      any Contribution intentionally submitted for inclusion in the Work
      by You to the Licensor shall be under the terms and conditions of
      this License, without any additional terms or conditions.
      Notwithstanding the above, nothing herein shall supersede or modify
      the terms of any separate license agreement you may have executed
      with Licensor regarding such Contributions.

   6. Trademarks. This License does not grant permission to use the trade
      names, trademarks, service marks, or product names of the Licensor,
      except as required for reasonable and customary use in describing the
      origin of the Work and reproducing the content of the NOTICE file.

   7. Disclaimer of Warranty. Unless required by applicable law or
      agreed to in writing, Licensor provides the Work (and each
      Contributor provides its Contributions) on an "AS IS" BASIS,
      WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
      implied, including, without limitation, any warranties or conditions
      of TITLE, NON-INFRINGEMENT, MERCHANTABILITY, or FITNESS FOR A
      PARTICULAR PURPOSE. You are solely responsible for determining the
      appropriateness of using or redistributing the Work and assume any
      risks associated with Your exercise of permissions under this License.

   8. Limitation of Liability. In no event and under no legal theory,
      whether in tort (including negligence), contract, or otherwise,
      unless required by applicable law (such as deliberate and grossly
      negligent acts) or agreed to in writing, shall any Contributor be
      liable to You for damages, including any direct, indirect, special,
      incidental, or consequential damages of any character arising as a
      result of this License or out of the use or inability to use the
      Work (including but not limited to damages for loss of goodwill,
      work stoppage, computer failure or malfunction, or any and all
      other commercial damages or losses), even if such Contributor
      has been advised of the possibility of such damages.

   9. Accepting Warranty or Additional Liability. While redistributing
      the Work or Derivative Works thereof, You may choose to offer,
      and charge a fee for, acceptance of support, warranty, indemnity,
      or other liability obligations and/or rights consistent with this
      License. However, in accepting such obligations, You may act only
      on Your own behalf and on Your sole responsibility, not on behalf
      of any other Contributor, and only if You agree to indemnify,
      defend, and hold each Contributor harmless for any liability
      incurred by, or claims asserted against, such Contributor by reason
      of your accepting any such warranty or additional liability.

   END OF TERMS AND CONDITIONS

   APPENDIX: How to apply the Apache License to your work.

      To apply the Apache License to your work, attach the following
      boilerplate notice, with the fields enclosed by brackets "{}"
      replaced with your own identifying information. (Don't include
      the brackets!)  The text should be enclosed in the appropriate
      comment syntax for the file format. We also recommend that a
      file or class name and description of purpose be included on the
      same "printed page" as the copyright notice for easier
      identification within third-party archives.

   Copyright {yyyy} {name of copyright owner}

   Licensed under the Apache License, Version 2.0 (the "License");
   you may not use this file except in compliance with the License.
   You may obtain a copy of the License at

       http://www.apache.org/licenses/LICENSE-2.0

   Unless required by applicable law or agreed to in writing, software
   distributed under the License is distributed on an "AS IS" BASIS,
   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
   See the License for the specific language governing permissions and
   limitations under the License.

### LLVM exception to the Apache License 2.0

The `wasi` crate offers this exception as one of its license choices:

As an exception, if, as a result of your compiling your source code, portions
of this Software are embedded into an Object form of such source code, you
may redistribute such embedded portions in such Object form without complying
with the conditions of Sections 4(a), 4(b) and 4(d) of the License.

In addition, if you combine or link compiled forms of this Software with
software that is licensed under the GPLv2 ("Combined Software") and if a
court of competent jurisdiction determines that the patent provision (Section
3), the indemnity provision (Section 9) or other Section of the License
conflicts with the conditions of the GPLv2, you may retroactively and
prospectively choose to deem waived or otherwise exclude such Section(s) of
the License, but only in their entirety and only with respect to the Combined
Software.

### SIL Open Font License 1.1

Copyright 2022 The Maple Mono Project Authors (https://github.com/subframe7536/maple-font)

This Font Software is licensed under the SIL Open Font License, Version 1.1.
This license is copied below, and is also available with a FAQ at:
https://openfontlicense.org


-----------------------------------------------------------
SIL OPEN FONT LICENSE Version 1.1 - 26 February 2007
-----------------------------------------------------------

PREAMBLE
The goals of the Open Font License (OFL) are to stimulate worldwide
development of collaborative font projects, to support the font creation
efforts of academic and linguistic communities, and to provide a free and
open framework in which fonts may be shared and improved in partnership
with others.

The OFL allows the licensed fonts to be used, studied, modified and
redistributed freely as long as they are not sold by themselves. The
fonts, including any derivative works, can be bundled, embedded,
redistributed and/or sold with any software provided that any reserved
names are not used by derivative works. The fonts and derivatives,
however, cannot be released under any other type of license. The
requirement for fonts to remain under this license does not apply
to any document created using the fonts or their derivatives.

DEFINITIONS
"Font Software" refers to the set of files released by the Copyright
Holder(s) under this license and clearly marked as such. This may
include source files, build scripts and documentation.

"Reserved Font Name" refers to any names specified as such after the
copyright statement(s).

"Original Version" refers to the collection of Font Software components as
distributed by the Copyright Holder(s).

"Modified Version" refers to any derivative made by adding to, deleting,
or substituting -- in part or in whole -- any of the components of the
Original Version, by changing formats or by porting the Font Software to a
new environment.

"Author" refers to any designer, engineer, programmer, technical
writer or other person who contributed to the Font Software.

PERMISSION & CONDITIONS
Permission is hereby granted, free of charge, to any person obtaining
a copy of the Font Software, to use, study, copy, merge, embed, modify,
redistribute, and sell modified and unmodified copies of the Font
Software, subject to the following conditions:

1) Neither the Font Software nor any of its individual components,
in Original or Modified Versions, may be sold by itself.

2) Original or Modified Versions of the Font Software may be bundled,
redistributed and/or sold with any software, provided that each copy
contains the above copyright notice and this license. These can be
included either as stand-alone text files, human-readable headers or
in the appropriate machine-readable metadata fields within text or
binary files as long as those fields can be easily viewed by the user.

3) No Modified Version of the Font Software may use the Reserved Font
Name(s) unless explicit written permission is granted by the corresponding
Copyright Holder. This restriction only applies to the primary font name as
presented to the users.

4) The name(s) of the Copyright Holder(s) or the Author(s) of the Font
Software shall not be used to promote, endorse or advertise any
Modified Version, except to acknowledge the contribution(s) of the
Copyright Holder(s) and the Author(s) or with their explicit written
permission.

5) The Font Software, modified or unmodified, in part or in whole,
must be distributed entirely under this license, and must not be
distributed under any other license. The requirement for fonts to
remain under this license does not apply to any document created
using the Font Software.

TERMINATION
This license becomes null and void if any of the above conditions are
not met.

DISCLAIMER
THE FONT SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND,
EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO ANY WARRANTIES OF
MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT
OF COPYRIGHT, PATENT, TRADEMARK, OR OTHER RIGHT. IN NO EVENT SHALL THE
COPYRIGHT HOLDER BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY,
INCLUDING ANY GENERAL, SPECIAL, INDIRECT, INCIDENTAL, OR CONSEQUENTIAL
DAMAGES, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING
FROM, OUT OF THE USE OR INABILITY TO USE THE FONT SOFTWARE OR FROM
OTHER DEALINGS IN THE FONT SOFTWARE.

## Verification and open gaps

- `internal/legal` tests the repository's own legal files and the pinned
  in-process Mosh and EternalTerminal provenance, so `go test
  ./internal/legal` fails if a required notice or provenance marker
  disappears.
- **Dependency baseline (2026-11-17):** the release validation job runs the
  pinned scanner `golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...`; upgrading
  the scanner is a dependency-baseline change and needs the same audit as a
  `go.mod` change. This baseline reports no vulnerabilities in the modules the
  app imports or in the standard library. `golang.org/x/net v0.62.0` and
  `golang.org/x/crypto v0.59.0` fixed the module-only findings recorded at the
  earlier baseline, and the toolchain move to Go 1.27.4 closes the one
  standard-library finding, GO-2026-6859 (HTTP/1 server crash due to a
  `MaxBytesReader` header race in `net/http`), which was reachable in the Go
  1.27.3 build. `go.mod` requires Go 1.27.4 and `flake.nix` overrides
  nixpkgs' Go 1.27.3 with 1.27.4 to match. The release gate is a point-in-time
  advisory check, not a standing guarantee.
- **Bundled Mosh client removed:** the former bundled `mosh-client` binary,
  its shipped Rust crate notices, and its packaged resources no longer ship.
  Every Mosh Session uses the in-process Go client described above.
- **Bundled ET client removed:** the former Netcatty-et-bin `et-bin-6.2.10-1`
  binary (`et`/`et.exe`), its provenance/license/README files, and its packaged
  resources no longer ship. Every EternalTerminal Session uses the in-process
  vendored et-go client described above.
- **Not established:** independent verification that the mosh-go portions
  contain no GPL-derived expression; legal conclusions on derivative-work
  status, MIT/GPL compatibility, and the effectiveness of the grants; ownership
  and AI-assistance provenance for mosh-go; OCB patent scope. The evidence is
  in `docs/audit/mosh-provenance.md`.
- **Gap, human action:** the published `v0.1.0` release remains uncorrected
  until a human with release rights applies
  `docs/releases/v0.1.0-correction.md` or publishes a corrective release.
