# Forge Live Human Verification Guide

This document defines the exact, reproducible manual verification steps for all features requiring human live verification in Forge.

Every step references a built binary via an explicit absolute-path variable `$forge` so no assumptions are made about system PATH.

## Setup Environment

Run all commands in PowerShell (Windows 10/11 or PowerShell Core):

```powershell
# Set absolute path to compiled forge binary
$forge = (Get-Item .\forge.exe).FullName
Write-Host "Using Forge binary at: $forge"

# Verify binary executes
& $forge --version
```

---

## 1. CI Status Check (ISSUE-2)

### Steps
1. Navigate to the GitHub repository: `https://github.com/ayushpatil0810/forge/actions`
2. Inspect the latest workflow run on branch `main`.
3. Check the matrix across:
   - `ubuntu-latest` (`1.24.x`, `stable`)
   - `macos-latest` (`1.24.x`, `stable`)
   - `windows-latest` (`1.24.x`, `stable`)
   - `lint` (gofmt, go mod tidy, govulncheck, golangci-lint)

### Expected Result
All jobs pass green. On Windows, MinGW provides `gcc` so `-race` runs cleanly.

### If It Fails
Record in `docs/PROGRESS.md` under **Known issues** (`ISSUE-2`):
- Note runner OS, Go version, and failed step log snippet.

---

## 2. Slice 6: Fresh Machine Check & Demo Recording

The v0.1.0 snapshot passed package smoke tests on all six release targets. The published archives passed checksum and license checks. The published Linux x64 build passed the offline demo in a clean Ubuntu Base userland, and the published Windows x64 build passed on the verification host. To verify first installation, use a machine without Forge or Go. Install Git 2.32 or newer for the demo's workspace checkpoints.

### Steps
1. Follow the [archive installation instructions](../README.md#release-archives), then run these commands from the extracted directory.

   On Windows:

   ```powershell
   .\forge.exe --version
   .\forge.exe --yes run --demo --demo-speed 0 --no-session --permission-mode accept-edits --output json "Fix the discount boundary"
   ```

   On Linux and macOS:

   ```bash
   ./forge --version
   ./forge --yes run --demo --demo-speed 0 --no-session --permission-mode accept-edits --output json "Fix the discount boundary"
   ```

2. Record the GIF from a source checkout using the [VHS demo instructions](demo/README.md).

### Expected Result
- Binary executes without missing runtime DLLs or C runtime errors.
- The headless demo reports `completed`. The first test fails as scripted, then the file read, edit, and test rerun succeed.
- Demo tape records `docs/demo/demo.gif` smoothly within 45–75 seconds.

### If It Fails
Record in `docs/PROGRESS.md`:
- Note OS distribution, missing dependencies, or rendering glitches in VHS.

---

## 3. Slice 7: Checkpoints and Undo

### Steps
```powershell
$scratch = Join-Path $env:TEMP ("forge-verify-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path $scratch | Out-Null
Set-Location $scratch
git init --quiet
'package demo', 'func discount(amount int) bool {', '    if amount > 100 { return true }', '    return false', '}' |
    Set-Content discount.go
$original = (Get-FileHash discount.go).Hash
$firstRun = & $forge --yes run --demo --demo-speed 0 --root $scratch --permission-mode accept-edits --output json "Fix the discount boundary" |
    Out-String | ConvertFrom-Json
Select-String -SimpleMatch 'if amount >= 100 {' discount.go
& $forge checkpoints list --root $scratch
& $forge undo --root $scratch
(Get-FileHash discount.go).Hash -eq $original
```

### Expected Result
- Workspace `.forge/` contains zero checkpoint files (shadow repo is strictly in `%LOCALAPPDATA%\forge\checkpoints`).
- Checkpoint lists previous state.
- `forge undo` restores `discount.go` byte for byte.

### If It Fails
Record in `docs/PROGRESS.md`:
- Note if files leak into workspace or if shadow repo lock contention occurs.

---

## 4. Slice 8: Setup Flow, Credentials, and Providers

### A. Non-Interactive / Dry-Run Check
```powershell
# Verify invalid --api-key flag is rejected with exit code 2
& $forge --api-key "sk-fake"
Write-Host "Exit code: $LASTEXITCODE" # Must be 2
```

### B. Live Provider Setup (Requires a Real API Key)
*(Cannot be dry-run without a real API key)*

```powershell
# First launch: setup screen asks for a provider, an API key, and a model ID you type
& $forge

# CLI alternative: enter the key at the hidden prompt
$provider = Read-Host "Provider ID (openai, gemini, or anthropic)"
& $forge auth login $provider

# Check credential status
& $forge auth status

# Run a live query from an empty scratch directory
$model = Read-Host "Model ID from your provider"
& $forge run --provider $provider --model $model --no-session --permission-mode plan "Reply with only the number 42. Do not use tools."
```

### C. Local Provider Check (Ollama or LM Studio)
*(Optional, if local server running)*

```powershell
# Start the local server and load a chat model first
$provider = Read-Host "Local provider ID (ollama or lmstudio)"
$model = Read-Host "Model ID shown by the local server"
& $forge run --provider $provider --model $model --no-session --permission-mode plan "Reply with only the number 42. Do not use tools."
```

### Expected Result
- Key securely stored in OS credential store (Windows Credential Manager / macOS Keychain / freedesktop Secret Service).
- `forge auth status` displays the provider and credential source. The key marker contains no key characters.
- Inference returns `42` without calling tools or leaking keys in terminal output or logs.

### If It Fails
Record in `docs/PROGRESS.md`:
- Note OS credential vault error, keychain daemon error, or endpoint URL normalization issue.

---

## 5. Slice 9: Sessions and Resumption

### Steps
Continue in the scratch workspace from section 3 after undo restores the fixture.

```powershell
& $forge sessions list --root $scratch
& $forge --yes run --resume $firstRun.session_id --demo --demo-speed 0 --root $scratch --permission-mode accept-edits --output json "Repeat the discount demo"
& $forge sessions doctor
& $forge audit verify --root $scratch
```

### Expected Result
- Session is automatically titled from first prompt.
- Session persists in the user SQLite database (`~/.forge/sessions.db`).
- Resumption restores full context and conversation history.
- `forge sessions doctor` reports `Database integrity: ok`.
- `forge audit verify` accepts the full audit chain across both runs with the resume fix applied. v0.1.0 restarts the sequence after resume.

### If It Fails
Record in `docs/PROGRESS.md`:
- Note SQLite lock or schema mismatch issues.

---

## 6. Slice 9a: Policy, Audit Log, and Secrets

*(Dry-runnable with `--demo`)*

### Steps
```powershell
$scratch = Join-Path $env:TEMP ("forge-verify-policy-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path $scratch | Out-Null
Set-Location $scratch
git init
New-Item -ItemType Directory -Path (Join-Path $scratch ".forge") | Out-Null

# 1. Project policy with untrusted allow rule + deny rule
$projPolicy = @'
{
  "allow": ["bash(*)"],
  "deny": ["bash(git push:*)"]
}
'@
$projPolicy | Set-Content (Join-Path $scratch ".forge\policy.json")

# 2. Check effective policy: allow rule must be ignored with warning
& $forge policy list --root $scratch

# 3. Policy check CLI
& $forge policy check bash "git push origin main" --root $scratch # Must be denied
& $forge policy check bash "go test ./..." --root $scratch       # Must ask (since allow was ignored)

# 4. Verify hard safety floor: dangerous command triggers ask even if allowed
& $forge policy check bash "go test -exec evil ./..." --root $scratch # Must ask/floor
```

Use [the session resume check](#5-slice-9-sessions-and-resumption) to generate and verify an audit log.

### Expected Result
- Output explicitly warns that project `allow` rule `bash(*)` is ignored.
- `git push` is blocked by project `deny` rule.
- `go test -exec` is caught by argument hazard safety floor.
- The workspace audit log is written under `~/.forge/audit/` with `0600` permissions on POSIX systems.
- `forge audit verify` returns 0 with intact SHA-256 tamper-evident hash chain.

### If It Fails
Record in `docs/PROGRESS.md`:
- Note if project policy allow rules were accepted (critical security bug).
- Note if tamper verification failed or audit log failed to append.

---

## 7. Slice 9b: Context Compaction & Token/Cost Budgets

*(Dry-runnable with mock provider)*

### Steps
```powershell
# 1. Unpriced models and budget exit codes
go test -v ./cmd/forge -run "TestBudget_UnknownPriceRefusesToStartWithExitCode2|TestBudget_HeadlessExitCode5"

# 2. Context compaction verification
go test -v ./internal/agent -run "TestScripted50TurnConversation_CrossingTiers"
go test -v ./internal/agent -run "TestCompactionRandomizedPropertyChecks"

# 3. TUI verification
go test -v ./internal/tui -run "TestTUI_CompactionEventsAndFooter|TestTUI_Commands_CostAndBudget"
```

### Expected Result
- `--max-cost` on unknown-priced model refuses to start with exit code 2.
- Headless execution exceeding budget halts with exit code 5 and JSON status `budget_exceeded`.
- 50-turn conversation crosses Tier 1 and Tier 2 compactions cleanly, preserves last 6 turns verbatim, and maintains uncompacted SQLite transcript.
- Compacted model view passes strict Anthropic, OpenAI, and Gemini message format validators without orphan tool results.

## 8. Release snapshot

From a clean clone with Go 1.27.4 and GoReleaser v2.20.2, run:

```bash
go version
go test ./internal/repocheck
go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...
goreleaser check
goreleaser release --snapshot --clean --skip=publish
```

Verify the six archives in `dist/` against `checksums.txt`. Expect Linux and macOS tarballs and Windows ZIP files for `amd64` and `arm64`. Inspect each archive for the executable, `LICENSE`, and bundled documentation. Run the version and offline demo checks from section 2 on each matching system.

Check CI on the exact candidate commit and obtain approval before pushing a release tag. After publication, download the release archives and repeat the checksum and license checks against the published assets.

