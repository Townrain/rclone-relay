# Third-Party Licenses & Notices

**Rclone Relay** itself is licensed under the [MIT License](LICENSE).

Distributed single-file binaries (`RcloneRelay.exe`, `rclone-relay`) statically link third-party open-source Go modules listed in [go.mod](go.mod) and [go.sum](go.sum). This document provides required attribution and license notices for compiled-in dependencies.

## Core Embedded Engine

- **rclone** (`github.com/rclone/rclone`)
  - License: **MIT License**
  - Copyright: Copyright (C) 2012 by Nick Craig-Wood and contributors
  - Upstream: https://github.com/rclone/rclone

## Weak Copyleft Compiled-in Dependencies

### GNU Lesser General Public License v3.0 (LGPL-3.0)

- **`github.com/cloudsoda/sddl`** (pulled in transitively by `github.com/rclone/rclone/backend/smb` via `github.com/cloudsoda/go-smb2`)
  - License: **LGPL-3.0**
  - Upstream: https://github.com/cloudsoda/sddl
  - **Compliance & Relinking Notice**: Rclone Relay is distributed as full open-source software under the MIT License with complete Go module source definitions (`go.mod` / `go.sum`). Any recipient may inspect, modify, substitute (e.g., via Go `replace` directive in `go.mod`), and rebuild/relink Rclone Relay binaries from source using standard Go toolchains (`go build ./cmd/rclone-relay`).

### Mozilla Public License 2.0 (MPL-2.0)

- **`github.com/hashicorp/go-cleanhttp`** — MPL-2.0 (https://github.com/hashicorp/go-cleanhttp)
- **`github.com/hashicorp/go-retryablehttp`** — MPL-2.0 (https://github.com/hashicorp/go-retryablehttp)
- **`github.com/hashicorp/go-uuid`** — MPL-2.0 (https://github.com/hashicorp/go-uuid)

Unmodified upstream source code for each MPL-2.0 module is publicly available at its respective repository above.

## Permissive Dependencies

All remaining compiled-in Go modules (including `golang.org/x/*`, AWS SDK for Go v2, Google API Go Client, `pkg/sftp`, `klauspost/compress`, `zeebo/blake3`, `rfjakob/eme`, `prometheus/client_golang`, `go.opentelemetry.io/otel`, etc.) are licensed under permissive licenses (**MIT**, **Apache-2.0**, **BSD-2-Clause**, **BSD-3-Clause**, **ISC**, or **CC0-1.0**).

To inspect the exact module versions compiled into your build, run:

```bash
go list -deps -f '{{if .Module}}{{.Module.Path}} {{.Module.Version}}{{end}}' ./cmd/rclone-relay | sort -u
```
