# Security Policy

## Supported Versions

Security fixes are provided for the latest release on the `main` branch.

| Version | Supported |
| :--- | :--- |
| `0.2.x` (latest) | Yes |
| `< 0.2.0` | No |

## Security Model & Guarantees

- **In-memory credentials only**: `rclone.conf` (plain or official `RCLONE_ENCRYPT_V0` encrypted format) is loaded strictly into process RAM via `internal/rclone/memstore.go`. Rclone Relay never writes credentials to `%APPDATA%`, the Windows Registry, or disk.
- **Zero local listening ports**: The embedded rclone Go engine and native Win32 desktop UI operate purely in-process with no child processes and no local HTTP/WebUI/RC ports.
- **Gated local deletion**: Source deletion is disabled by default and only runs after full upload + verification passes, guarded by `CheckSafeToDelete` (rejects roots, system directories, UNC paths, symlinks/junctions, directories, and protected app directories).
- **Verifiable releases**: Every GitHub Release includes `SHA256SUMS.txt` generated directly in GitHub Actions.

## Reporting a Vulnerability

**Please do not report security vulnerabilities through public GitHub Issues.**

Instead, report vulnerabilities privately via GitHub's private vulnerability reporting:

- Open a private advisory at: https://github.com/Townrain/rclone-relay/security/advisories/new

Please include:
- Affected version (`rclone-relay version`) and OS/architecture
- Steps to reproduce or proof-of-concept
- Potential impact (e.g., key exposure, unintended deletion, integrity bypass)

> **Reminder**: Never attach real `rclone.conf` files, OAuth tokens, or obscured/plain passwords to issues, pull requests, or logs.
