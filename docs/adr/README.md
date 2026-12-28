# Architecture Decision Records

This directory contains Architecture Decision Records (ADRs) for the swe-swe project.

## Format

```markdown
# ADR-NNN: Title

**Status**: Proposed | Accepted | Deprecated | Superseded by ADR-XXX
**Date**: YYYY-MM-DD
**Research**: [optional link to research/ file]

## Context
Why we need to make this decision.

## Decision
What we decided.

## Consequences
Good: ...
Bad: ...
```

## Index

| ADR | Title | Status |
|-----|-------|--------|
| [001](0001-metadata-storage-location.md) | Metadata storage location | Accepted |
| [002](0002-path-based-routing.md) | Path-based routing over subdomains | Accepted |
| [003](0003-websocket-protocol-design.md) | WebSocket protocol design | Accepted |
| [004](0004-multi-viewer-pty-sharing.md) | Multi-viewer PTY sharing | Accepted |
| [005](0005-browser-automation-architecture.md) | Browser automation architecture | Accepted |
| [006](0006-nginx-sidecar-for-vscode.md) | nginx sidecar for VSCode | Accepted |
| [007](0007-conditional-dockerfile-generation.md) | Conditional Dockerfile generation | Accepted |
| [008](0008-forwardauth-unified-auth.md) | ForwardAuth unified authentication | Accepted |
| [009](0009-syscall-exec-for-up.md) | syscall.Exec for swe-swe up | Accepted |
| [010](0010-session-restart-behavior.md) | Session restart behavior | Accepted |
| [011](0011-vt100-emulation-snapshots.md) | VT100 emulation for snapshots | Accepted |
| [012](0012-enterprise-ssl-cert-handling.md) | Enterprise SSL certificate handling | Accepted |
| [013](0013-docker-socket-mounting.md) | Docker socket mounting | Accepted |
| [014](0014-slash-commands-cloning.md) | Slash commands cloning | Accepted |
| [015](0015-chunked-websocket-snapshots.md) | Chunked WebSocket snapshots | Accepted |
| [016](0016-ios-safari-websocket-self-signed-certs.md) | iOS Safari WebSocket with self-signed certs | Accepted |
| [017](0017-tmpfs-uploads.md) | Tmpfs for file uploads | Accepted |
| [018](0018-session-naming.md) | Session naming | Accepted |
| [019](0019-terminal-recording.md) | Terminal recording with script command | Accepted |
| [020](0020-git-worktree-integration.md) | Git worktree integration for sessions | Accepted |
| [021](0021-worktree-mount-path.md) | Worktree mount path | Accepted |
| [022](0022-simplified-worktree-exit.md) | Simplified worktree exit | Accepted |
| [023](0023-unique-mcp-server-name.md) | Unique MCP server name | Accepted |
| [024](0024-debug-injection-proxy-security.md) | Debug injection proxy security | Accepted |
| [025](0025-per-session-preview-ports.md) | Per-session preview ports | Accepted |
| [026](0026-mcp-debug-channel-tools.md) | MCP debug channel tools | Accepted |
| [027](0027-websocket-proxy-relay.md) | WebSocket proxy relay | Accepted |
| [028](0028-preview-shell-page.md) | Preview shell page architecture | Accepted |
| [029](0029-embedded-container-templates.md) | Embedded container templates | Accepted |
| [030](0030-three-way-merge-update.md) | Three-way merge for swe-swe file updates | Accepted |
| [031](0031-upsert-mcp-servers.md) | Upsert MCP servers | Accepted |
| [032](0032-proxy-port-range-below-ephemeral.md) | Proxy port range below ephemeral | Accepted |
| [033](0033-port-with-path-fallback-proxy.md) | Port-based proxy with path-based fallback | Accepted |
| [034](0034-per-session-chrome-vnc.md) | Per-session Chrome/VNC | Accepted |
| [035](0035-on-demand-browser-startup.md) | On-demand browser startup via mcp-lazy-init | Accepted |
| [036](0036-vscode-opt-in.md) | VS Code (code-server) as opt-in flag | Accepted |
| [037](0037-dockerfile-only-mode.md) | `--dockerfile-only` single-container mode | Accepted |
| [038](0038-cookie-secure-flag.md) | Hybrid cookie secure flag | Accepted |
| [039](0039-strip-csi3j-viewport-fix.md) | Strip CSI 3J to prevent xterm.js viewport jump | Accepted |
| [040](0040-same-origin-vnc-readiness-probe.md) | Same-origin VNC readiness probe | Accepted |
| [041](0041-deferred-log-compression.md) | Deferred log compression | Accepted |
| [042](0042-tunnel-subprocess-supervisor.md) | Tunnel-mode subprocess supervisor | Accepted |
| [043](0043-tunnel-mode-not-a-sidecar.md) | Tunnel mode is not a runtime sidecar | Accepted |
| [044](0044-per-session-credential-broker.md) | Per-session credential broker | Accepted |
| [045](0045-preview-host-demux.md) | Preview host-demux (vhost apps) | Accepted |
| [046](0046-wildcard-host-demux.md) | Wildcard host-demux (one port, no tunnel) | Accepted |
| [047](0047-team-portal-is-a-role.md) | The team portal is a role, not a service | Accepted |
| [048](0048-saved-secrets-are-encrypted-in-the-browser.md) | Saved secrets are encrypted in the browser | Accepted |
| [049](0049-portal-guests-observe-and-chat.md) | Portal guests observe and chat | Accepted |
