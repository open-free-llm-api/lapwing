# Security Policy

## Supported Versions

Security fixes are applied to the latest release on the `main` branch.

## Local-First Security Model

Lapwing is designed to run locally on your machine with minimal attack surface:

- **Credential isolation**: Provider API keys, Service Account JSON, and gateway keys are stored in `~/.lapwing/gateway.db` (`0600` file permissions) rather than plaintext `config.toml`.
- **Encrypted backups**: `.lapwing-backup` exports are encrypted locally using PBKDF2-SHA256 key derivation and AES-256-GCM authenticated encryption.
- **Localhost binding by default**: The gateway listens on `127.0.0.1:8399` by default, with localhost gating on admin, config, backup, and agent endpoints.
- **Outbound hygiene & SSRF protection**: Sensitive local headers are stripped before forwarding upstream, and remote media URL downloads enforce private-IP/SSRF blocks.
- **Official APIs only**: Lapwing communicates directly from your machine to documented upstream API endpoints without consumer-subscription token proxying or background inference polling.

## Reporting a Vulnerability

**Please do not report security vulnerabilities through public GitHub issues.**

Instead, please report them privately via **GitHub Security Advisories**:

- Open a private vulnerability report at: `https://github.com/open-free-llm-api/lapwing/security/advisories/new`

When reporting, please include:
1. A clear description of the vulnerability and its potential impact;
2. Minimal reproduction steps or a proof-of-concept;
3. Affected version(s) and operating system.

We aim to acknowledge reports within **72 hours** and work with you on a coordinated fix and disclosure timeline.
