# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.3.0] - 2026-12-25

### Added
- **Optional Systematic Reed-Solomon Erasure Coding & Self-Healing (`-parity` / GUI 纠删冗余片)**: Stream-generates `P` parity shards (`<FileName>.parityNNNofPPP.rs`, zero temp disk, `< 1 MiB` RAM via `klauspost/reedsolomon`) while keeping the `K` data slices 100% untouched (preserving zero format lock-in). During `Restore`, if up to `P` data slices are missing or silently corrupted in place, Rclone Relay automatically detects bad shards via per-shard SHA-256 and losslessly reconstructs the file in a single zero-temp-disk streaming pass.
- **Remote Plain-JSON Manifest (`<FileName>.relay.json`, ~2 KB)**: Enables cross-machine hash-verified resume, automatic per-slice & whole-file SHA-256 verification on restore, and self-healing metadata without introducing proprietary archive lock-in.
- **Range-Sampling Verification (`-verify sample`)**: Checks exact remote object size via direct `StatRemote` (`NewObject`, bypassing OpenList directory list caches) plus byte-for-byte comparison of Head + Tail + 2 crypto-random interior 1 MiB Range windows (~4 MiB per slice) — cutting download verification bandwidth by >99.9% on rate-limited consumer clouds.
- **Single-Pass Dual Hashing (`MD5 + SHA-256`)**: Computes both MD5 and SHA-256 in a single streaming pass with retry-safe state checkpointing; Restore accepts either 32-hex MD5 or 64-hex SHA-256.

### Changed
- **Simplified Default Templates**: Removed redundant `chunker` layering from `config/rclone.conf.example` and `profiles/openlist-gateway.example.json` (now recommending direct `crypt -> webdav`, avoiding `chunker` orphan chunks and filename truncation while retaining built-in compatibility).
- **Cache-Safe Quick Verification**: `quick` verification now probes individual remote objects directly via `StatRemote` instead of listing the entire directory.
- **Documentation**: Added zero-lock-in standalone emergency restore commands (`rclone copy` + `copy /b` / `cat`) and explicit non-goals guidance in `README.md`.

## [0.2.1] - 2026-12-25

### Added
- **Dual Windows portable release packages**: Alongside the standard keyless portable archive (`*-windows-amd64-portable.zip`), GitHub Releases now also ship an all-in-one `*-windows-amd64-with-openlist.zip` bundle containing a clean, unmodified official `openlist.exe` fetched directly from `OpenListTeam/OpenList` during CI packaging (zero bundled user data or credentials).
- **Local `-PackWithOpenList` support**: `scripts/build.ps1 -PackWithOpenList` builds the clean OpenList bundle locally while strictly copying only `openlist.exe`.
- **Security & compliance documentation**: Added `SECURITY.md`, `THIRD_PARTY_NOTICES.md`, `CONTRIBUTING.md`, and sanitized GitHub Issue templates.

### Changed
- **License**: Relicensed project from MIT to **GNU AGPL-3.0** (full dependency audit confirmed all 118 compiled-in Go modules and bundled official OpenList are compatible).
- **Dependencies & CI hardening**: Updated `golang.org/x/term` (`v0.49.0`), `golang.org/x/sys` (`v0.51.0`), and GitHub Actions (`upload-artifact@v7`, `download-artifact@v8`, `create-pull-request@v8`), and passed dynamic workflow inputs strictly via `env:`.

## [0.2.0] - 2026-12-25

### Added
- **Embedded rclone Go engine (`v1.76.1`)**: Direct in-process streaming uploads, readback MD5 verification, zero-temp restores, and 16 built-in storage/wrapper backends (`crypt`, `chunker`, `webdav`, `s3`, `sftp`, `smb`, `ftp`, `b2`, `onedrive`, `drive`, etc.) with zero external `rclone.exe` binary and zero child processes.
- **Pure-Go native Windows Win32 desktop GUI (`RcloneRelay.exe`)**: Zero browser/WebView2, zero local HTTP ports, ComCtl32 v6 PerMonitorV2 high-DPI support, embedded multi-size app icon, Light/Dark themes, and 23 circular `?` inline help badges (hover tooltip + click dialog).
- **Smart drag-and-drop & in-memory encrypted `rclone.conf` unlock**: Drag `rclone.conf` (plain or official `RCLONE_ENCRYPT_V0`) and/or backup files onto the `.exe` icon or open window for instant auto-detection; encrypted configs unlock strictly in RAM via native password dialog (and interactive TTY prompt in CLI); built-in `加密导出 rclone.conf` export.
- **Pluggable Gateway interface (`internal/gateway`)**: Completely decoupled from OpenList (`none` direct mode, `openlist`, generic `http`).
- **Reliable streaming transfer & restore engine**: Parameterized slice threshold/size, hard max cap, self-describing `.partNNNofMMM` naming (detecting middle gaps, tail truncation, and mixed slice plans, while staying backward-compatible with legacy `.partNNN`), hash-verified piece-level resume, whole-file `file_md5` receipts, two-stage verification, gated single-file local deletion, and shared-PC trace cleanup.
- **Automated CI / Release / Upstream rclone Sync Bots**: GitHub Actions workflows (`ci.yml`, `release.yml`, `sync-rclone-upstream.yml`), Dependabot (`dependabot.yml`), and local `scripts/update-rclone.ps1`.
