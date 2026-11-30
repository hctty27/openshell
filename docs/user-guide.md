# OpenShell User Guide

Detailed instructions for configuring and using OpenShell. For the product overview and downloads, see the [project README](../README.md).

[简体中文](user-guide.zh-CN.md) · [Official website](https://openshell.testnb.me/) · [GitHub Releases](https://github.com/hctty27/openshell/releases/latest)

---

## Quick start

1. **Add a session.** Enter the host, port, username, and password or private-key details. Single-click a session to inspect it; double-click to connect.
2. **Verify the server.** Check the SSH host-key fingerprint before trusting the first connection. A changed trusted fingerprint blocks the connection.
3. **Choose your workspace.** Use tabs and split panes for terminals, or open SFTP from the terminal toolbar to manage files.
4. **Set your preferences.** In Settings, use **General** for language and application appearance, **Terminal** for terminal options, and **Connection** for keepalive, reconnection, and disconnect behavior.

The interface defaults to English; switch to Simplified Chinese in Settings → General. You can edit a connected session: its name and folder update immediately, while host, port, user, and authentication changes apply on the next connection.

### Terminal workflow

- Double-click a connected tab to open another independent connection with the same session name. Drag tabs to reorder them, or use Alt+Shift+Left/Right Arrow. The `+` button opens the session picker.
- Connect two sessions, select the split partner, and switch between horizontal and vertical layouts. Drag the divider to resize the panes.
- Enable selection-to-copy and right-click paste in Settings if desired. Multiline paste can require confirmation.
- Choose a global terminal palette or override it per session; changes apply without reconnecting. The quick-command bar supports a single scrolling row or multiple rows.
- Configure disconnect behavior to return to a local shell, keep the disconnected tab, or close it. Local choices include Windows PowerShell, PowerShell 7, CMD, and WSL. Automatic reconnection applies to unexpected disconnects, not a manual disconnect. Closing an active SSH tab or exiting while connections are live requires confirmation.
- Use **Manage** in the quick-command bar to add commands. Each line break sends Enter; without a final line break, the last line is inserted without executing. Run these only when the terminal is ready to receive shell input.

## AI assistance (optional)

Configure one or more model profiles in **Settings → AI**. Each profile uses a provider name, API Base URL, API key, and model ID. OpenShell supports compatible model APIs; availability and tool behavior depend on the provider and model.

- **Global AI assistant:** select one or more connected SSH sessions and ask the assistant to inspect, diagnose, or perform remote tasks through its independent SSH execution path where supported.
- **Terminal AI:** work with the active SSH terminal. Supported interactive workflows include MySQL/MariaDB, Redis, PostgreSQL (`psql`), and Python. Current-terminal execution is limited to the active session.
- **Execution control:** choose risk-based review or fully automatic mode. In review mode, ordinary project/application file edits through SFTP and pure Python calculations can run without a prompt when the model classifies them as low risk; the model should request approval only for meaningful risks. OpenShell still enforces approval for sensitive paths, system or shell startup files, unverified symlink targets, dangerous commands, and Python code it cannot prove safe. Recognized project build/test workflows (restricted build/test/check commands for Go, npm/pnpm/yarn, Cargo, Maven, Gradle, Make and Docker Compose build/ps/log inspection) can run without routine prompts: review mode lets the model request approval for contextual risk, while automatic mode skips that extra model prompt. Project-local dependency installs are handled in task context. Independent SSH supports only a validated `cd /absolute/project/path && recognized command` form. Unknown commands, arbitrary scripts/interpreters, complex shell chains, variable expansion and file reads whose real targets cannot be verified remain approval-gated; use SFTP for ordinary file reads and edits. Fully automatic mode does not rely on model approval for ordinary SFTP writes, but keeps the same protected-path and command-safety checks. Terminal readiness is checked before commands are sent; when a safe shell state cannot be verified, execution is refused. Terminal AI also provides a take-control action to stop AI operation and return control to the user.

AI prompts and the context needed for a request are sent to the model provider you configured when you use AI. Review the [privacy policy](../PRIVACY.md) and your provider's data-handling terms before sending sensitive information.

## Files and transfers

### SFTP

Open the file manager from a connected SSH tab. It reuses the authenticated connection and offers local/remote browsing, drag-and-drop transfers, a task queue, cancellation, retry, and verified-prefix resume.

- **Remote editing:** UTF-8 text files up to 1 MiB, with a remote-version check before saving.
- **Directory sync:** preview local-to-remote or remote-to-local changes based on size and modification time. Newer destination files are skipped; the current sync workflow does not delete files.
- **Permissions:** review and confirm changes for up to 200 selected items.

### Open SFTP in the terminal's directory

OpenShell recognizes directory reports from **OSC 7**, **OSC 1337**, and **OSC 0/2 titles** such as `user@host:/path`. If the remote shell already reports its directory, no extra setup is needed. Otherwise SFTP falls back to the known initial directory, or its default directory if the reported path is unavailable. It does not inject hidden `pwd` commands into an interactive program.

<details>
<summary>Enable directory reporting for remote Bash</summary>

Add the following once to the remote `~/.bashrc`. It preserves an existing `PROMPT_COMMAND` and escapes URI-sensitive characters in the path.

```bash
__openshell_report_cwd() {
  local path="${PWD//%/%25}"
  path="${path//#/%23}"
  path="${path//\?/%3F}"
  printf '\033]7;file://%s%s\007' "${HOSTNAME:-localhost}" "$path"
}
if declare -p PROMPT_COMMAND 2>/dev/null | grep -q '^declare -a'; then
  PROMPT_COMMAND+=(__openshell_report_cwd)
else
  PROMPT_COMMAND="${PROMPT_COMMAND:+${PROMPT_COMMAND};}__openshell_report_cwd"
fi
```

Reconnect to apply the change. Each new prompt reports the current directory; opening SFTP after `cd /some/path` uses that reported path.

</details>

### ZMODEM: `rz` / `sz`

OpenShell Windows uses only its **Go + native Rust** ZMODEM engine. Install `lrzsz` on the remote Linux host. At a verified ordinary POSIX Shell prompt, enter `rz` to upload one local file, `rz -y` (or `rz --overwrite`) to upload one file with permission to overwrite a same-named remote file, or `sz /path/to/file` to download a remote file. OpenShell's built-in picker appears and its transfer center shows progress. Windows releases include the Rust sidecar and first-party `rz.exe` / `sz.exe` launcher helpers; these launcher stubs forward protocol data to the Rust sidecar and **are not** the old `trzsz-go` compatibility engine.

Remote-initiated transfers are also handled automatically: if the remote host starts `sz` or `rz` itself (a script, `bash -c`, a history command, or a compound line such as `cd dir && sz file`), OpenShell detects the ZMODEM handshake, opens the same picker, and uses the Rust sidecar on the current SSH PTY. On an interactive Bash session the client installs a short-lived shell hook so a successful transfer can restore the same terminal without reconnecting. Other shells (zsh, dash, fish), nested shells, a cancelled remote-initiated picker on v1.0.35, or a transfer that cannot be verified still keep the terminal locked and show an in-pane reconnect button. See [Remote-initiated ZMODEM](native-zmodem-passive.md) for the protocol rules and limits. Candidate builds containing #317 additionally attempt to recover from cancellation and transfer failure when a verified Bash exit marker is available.

Normal terminal input and paste remain blocked while native transfer owns the SSH PTY. Cancel **only** with the transfer center cancel button, not terminal Ctrl+C. The SSH input/output gates restore ordinary terminal interaction after verified remote completion. If a remote ZMODEM handshake appears without a native authorized lease, OpenShell quarantines binary output and requires reconnect, rather than letting protocol bytes reach terminal history or Terminal AI.

The `trzsz-go` filter, `trz`/`tsz` and legacy rz/sz fallback are no longer available. Overwrite upload requires a separate confirmation in the file picker and uses remote `rz -q -y`. If interrupted or cancelled, an existing remote file may be incomplete; this is not a transactional replacement. Wildcards, pipelines, multi-file and complex-shell transfers are not covered by native automatic takeover. Use the SFTP panel for these cases, non-POSIX shells, directories, batch transfers, JumpServer, tmux/screen and resume workflows. Ordinary SSH output, text copy and session switching remain available.

## Import and backup

| Source | What is included | What to configure again |
| --- | --- | --- |
| Xshell `.xts` / `.xsh` | SSH connection settings and folder structure; UTF-16 and UTF-8 files are supported. Preview and select sessions, then skip or rename duplicate names. | Passwords and private-key authentication. Xshell-encrypted credentials, Telnet, proxy, and jump-host settings are not imported. |
| OpenShell JSON backup | Saved SSH sessions and nested folders. Export and restore through Settings → General → Session backup. | Credentials and private-key files. Appearance preferences are not included in session backups. |

To migrate from Xshell, export sessions, choose **Import Xshell** in OpenShell's session panel, review the import, and re-enter authentication details before connecting.

## Local data and privacy

| Data | Storage |
| --- | --- |
| Sessions, folders, preferences, trusted host keys | `%APPDATA%\OpenShell\state.db` |
| Passwords and private-key passphrases | Windows Credential Manager, under OpenShell entries. |
| Private keys | Your selected files; OpenShell stores their paths. |

OpenShell connects to configured SSH/SFTP servers when requested. Legacy AI configurations and conversations from earlier versions may remain in the local database after upgrading; this release does not delete them automatically.

## Development

**Stack:** Go · Wails v3.1.0 · React · TypeScript · xterm.js · SQLite.

Use a Windows development environment with Go 1.26+, a current Node.js 22 release compatible with the locked Vite version, npm, and WebView2. Dependency versions are recorded in [go.mod](../go.mod) and [frontend/package-lock.json](../frontend/package-lock.json).

```sh
git clone https://github.com/hctty27/openshell.git
cd openshell
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
cd frontend
npm ci
cd ..
wails3 dev
```

Build the Windows x64 executable:

```sh
wails3 generate bindings -names -ts
wails3 generate syso -manifest build/windows/wails.exe.manifest -icon build/windows/icon.ico -info build/windows/info.json -arch amd64 -out rsrc_windows_amd64.syso
go build -tags production -trimpath -ldflags="-H windowsgui -s -w" -o build/bin/OpenShell.exe .
```

Output: `build/bin/OpenShell.exe`. Ensure `build/windows/icon.ico` has been generated before building. This build does not package the ZMODEM helpers. For the bundled utilities, run [scripts/prepare_native_zmodem_windows.ps1](../scripts/prepare_native_zmodem_windows.ps1) in PowerShell after building. The [Windows release workflow](../.github/workflows/windows-release.yml) contains the full icon-generation, installer, and portable-package steps.

<details>
<summary>Validation and release workflow</summary>

Run from the repository root:

```sh
go test -race ./...
go vet ./...
cd frontend
npm test -- --run
npm run build
npx playwright install chromium
npx playwright test
```

Backend tests use controlled SSH servers and mock APIs. Browser tests use a mock Wails bridge and do not replace native Windows acceptance testing.

- [CI](../.github/workflows/ci.yml) runs Go race tests, `go vet`, frontend tests, a production frontend build, and selected Chromium regressions on pull requests and `main` pushes.
- [Windows terminal smoke](../.github/workflows/windows-terminal-smoke.yml) covers relevant terminal, SSH, SFTP, and ConPTY pull requests.
- [Windows release](../.github/workflows/windows-release.yml) publishes only after the release marker changes on `main` and CI passes. It retains the three newest Releases plus v1.0.0 and later major-version milestones, keeps older Git tags, and retains final build artifacts for seven days. Manual runs create artifacts without publishing a Release.

**Recommended:** Open [Publish OpenShell (one click)](../.github/workflows/publish.yml) in GitHub Actions, select `main`, choose `patch` (default), `minor`, or `major`, and click **Run workflow**. It synchronizes the version marker, npm metadata, Windows version info and changelog; commits the release metadata; runs Go/frontend verification on that exact commit; reuses the tested frontend bundle for the Windows build; then publishes the installer and portable ZIP. If packaging fails after version preparation, rerun the workflow to resume the unpublished version without incrementing it twice. Use only one release workflow at a time.

**Legacy/manual:** You may still update `.github/release-version.txt`, `frontend/package.json`, `frontend/package-lock.json`, and `CHANGELOG.md` together, then merge to `main`; the existing release-marker CI path remains supported.

</details>

## Project notes

- Windows x64 is the currently delivered desktop platform. macOS and Linux desktop packages are not provided.
- ProxyJump/jump hosts, SSH agent authentication, cloud sync, and quick-command parameter placeholders are not currently supported.
- Native Windows input methods, clipboard behavior, credential storage, transfer edge cases, and performance require real-device validation. Tool-call compatibility depends on your API provider and model.
- Terminal-context attachments are limited to 200 lines / 32 KiB. A preview may omit a truncation notice if older terminal history was already trimmed.

For implementation details and verification scope, see [Windows acceptance](windows-acceptance.md), [stability acceptance](stability-acceptance.md), and [internationalization](internationalization.md). These supporting documents currently include Chinese content.

Bug reports and focused pull requests are welcome. Include the OpenShell version, Windows version, reproduction steps, and redacted logs in an [issue](https://github.com/hctty27/openshell/issues). Keep the English and Chinese READMEs aligned when changing documented behavior.

## License and code signing

OpenShell is licensed under the **[MIT License](../LICENSE)**. Bundled third-party components retain their own licenses; The Windows ZMODEM distribution includes only first-party launchers and the native Rust sidecar, not legacy lrzsz/MSYS2 binaries or the trzsz-go filter. Go, Rust and npm dependencies retain their respective third-party licenses; see the [SBOM](sbom.md).

Free code signing provided by [SignPath.io](https://about.signpath.io/), certificate by [SignPath Foundation](https://signpath.org/). This is the intended provider attribution **if the application is approved and signing is enabled**. The original v1.0.0 Windows downloads are unsigned. Foundation approval and the first signed release have not been confirmed; consult each Release for the actual signing state.

Only trusted main-branch releases may be signed. Until the maintainer enables `SIGNPATH_REQUIRED=true`, releases without a signing token remain unsigned; once required, missing signing credentials block release publishing. Check each Release's notes for its actual signing status. The application executable and installer are built through GitHub Actions; the portable ZIP contains the application executable. Only artifacts built from this repository's source code are submitted for signing.

**Committer, reviewer, and signing approver:** [hctty27](https://github.com/hctty27).
