# Forge

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/branding/readme-dark.png">
    <source media="(prefers-color-scheme: light)" srcset="assets/branding/readme-light.png">
    <img alt="Forge" src="assets/branding/readme-light.png" width="100%">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/ayushpatil0810/forge/releases"><img alt="Releases" src="https://img.shields.io/github/v/release/ayushpatil0810/forge?style=flat-square&amp;color=C44E00&amp;label=release"></a>
  <a href="https://go.dev/"><img alt="Go" src="https://img.shields.io/badge/Go-00ADD8?style=flat-square&amp;logo=go&amp;logoColor=white"></a>
  <a href="https://github.com/ayushpatil0810/forge/actions"><img alt="Actions" src="https://img.shields.io/badge/CI-actions-41444D?style=flat-square"></a>
</p>

**Forge** is an open-source terminal coding agent written in Go. Connect a provider with your own key or use a local model. Forge can inspect a workspace, preview file edits, run tests, and restore workspace files from checkpoints.

[Download Forge](https://github.com/ayushpatil0810/forge/releases/latest) · [Installation and setup](#quickstart) · [Provider support](#provider-support-matrix)

![Forge’s offline demo shows a failing discount test, the proposed one-line edit, and the passing result.](docs/demo/demo.gif)

Try the scripted demo in a disposable workspace. It uses no API key.

```sh
forge --demo --no-session
```

---

## Highlights

- **Multi-Provider Architecture**: Hosted models from **OpenAI**, **Anthropic**, and **Google Gemini**, local models through **Ollama** and **LM Studio**, and an offline deterministic **Mock Replayer**.
- **Shadow Git Checkpoints & Undo**: Snapshot workspace files before mutating tools. Review affected paths with `/undo` or `/restore`, then confirm the file restore.
- **Fix Loop**: Inspect failures, preview targeted edits, and rerun verification within configured turn and budget limits.
- **Safety First (`SEC-1`–`SEC-6`)**: Four permission policies (`ask`, `accept-edits`, `plan`, `yolo`), dangerous command interception, protected path enforcement (`.git/`, `.env*`, `.ssh/`), process-tree isolation, and zero project credentials.
- **Interactive Terminal UI**: Bubble Tea TUI featuring live syntax rendering, colorized unified diff previews, real-time command streaming, and tool card toggling (`Ctrl+O`).
- **Semantic Themes**: Forge Dark and Forge Light, existing colorways, automatic background detection, and monochrome fallback. See [theme selection](themes/README.md).
- **Scriptable Headless Mode**: Canonical `forge run "prompt"` with structured output (`--output text|json|stream-json`), turn limits, and standardized exit codes.
- **Single Executable**: Release builds use `CGO_ENABLED=0` and package one `forge` executable per target. Download size varies by archive.

---

## Provider Support Matrix

| Provider | Status | Live Verification |
| :--- | :--- | :--- |
| **OpenAI** | Live-tested | Explore, edit, and fix-loop workflows verified on a live endpoint |
| **Anthropic** | Implemented | Contract-tested; experimental, not live-verified |
| **Google Gemini** | Implemented | Live chat smoke test passed with Gemini 2.5 Flash. Tool calls are contract-tested. |
| **Ollama (Local)** | Local runtime | Contract-tested; zero-cost local open weights |
| **LM Studio (Local)** | Local runtime | Live local chat passed against llama.cpp through the LM Studio adapter. The LM Studio app check is pending. |
| **Mock Replayer** | Offline demo and testing | Deterministic demo and integration fixtures verified in CI |

On first launch, use `Ctrl+L` to discover models from the provider, or enter a model ID. Press `Ctrl+K` to search commands from chat. See [provider setup](docs/providers.md) and [local models](docs/local-models.md).

---

## Architecture

Forge enforces a strict decoupled design: the core agent engine never imports Bubble Tea, lipgloss, or frontend packages. It interacts exclusively through a typed, JSON-serializable `Session` interface and `Event` stream.

```mermaid
graph TD
    CLI["CLI / Headless Mode"]
    TUI["Bubble Tea TUI"]
    Desktop["Desktop App (Wails + React, Phase 2)"]

    subgraph Core ["Engine Core (internal)"]
        Session["Session Interface"]
        Loop["Agent Loop & Stall Guards"]
        LLM["Provider Adapters (internal/llm)"]
        Tools["Tool Registry (internal/tools)"]
        Perm["Permission Engine (internal/permission)"]
    end

    subgraph Providers ["Model Providers"]
        Anthropic["Anthropic"]
        OpenAI["OpenAI"]
        Gemini["Google Gemini"]
        Mock["Mock Replay Engine"]
    end

    CLI --> Session
    TUI --> Session
    Desktop -.-> Session

    Session --> Loop
    Loop --> LLM
    Loop --> Tools
    Loop --> Perm

    LLM --> Anthropic
    LLM --> OpenAI
    LLM --> Gemini
    LLM --> Mock
```

For detailed component designs and execution flowcharts, see [docs/architecture.md](docs/architecture.md).

---

## Quickstart

### 1. Installation

#### Release archives

Download the archive for your OS and architecture from the [Forge releases page](https://github.com/ayushpatil0810/forge/releases/latest). Releases include Linux and macOS tarballs and Windows ZIP files for both `amd64` and `arm64`.

Compare the archive's SHA-256 hash with its entry in `checksums.txt` before extracting it. Use `Get-FileHash <archive>` in PowerShell, `sha256sum <archive>` on Linux, or `shasum -a 256 <archive>` on macOS. From the extracted directory, run `.\forge.exe --version` on Windows or `./forge --version` on Linux and macOS.

Foundry also ships a command named `forge`. If both are installed, use the executable's full path to select this Forge.

Install Git 2.32 or newer and make it available on `PATH` to use workspace checkpoints.

#### Build from Source
Use Go 1.27.4 to match the release toolchain.

```bash
git clone https://github.com/ayushpatil0810/forge.git
cd forge
go build ./cmd/forge
```

This produces `forge` on Linux and macOS or `forge.exe` on Windows. Run `./forge --version` or `.\forge.exe --version` from the checkout. Add the executable to your `PATH` to run the examples below as `forge`.

### 2. First launch

Open Forge in the repository you want to work in:

```bash
forge
```

Forge opens setup when the provider or model is missing, or a hosted provider needs credentials:

1. Choose a provider: Anthropic, OpenAI, Gemini, Ollama, or LM Studio.
2. Paste an API key for a hosted provider. The key is stored in the OS keychain and is not written to a config file. Ollama and LM Studio do not ask for a key.
3. Press `Ctrl+L` to test the endpoint and discover models, or enter a model ID. Use `Tab` to edit the endpoint, `Ctrl+A` for context and pricing overrides, and Enter to save.

You do not set an environment variable to open the app. If `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, or `GEMINI_API_KEY` is already set, that value is used instead of the saved key.

After setup, the chat screen is where you send messages. Use these commands to manage or switch models:

| Command | What it does |
| :--- | :--- |
| `/settings` | Configure providers, credentials, endpoints and the default model. |
| `/models` | Search saved models and switch for this session. |
| `/model <id>` | Switch to a model ID on the current provider. |
| `/sessions` or `/new` | Search saved conversations or start a fresh one. |
| `/diff` | Review recorded Forge edits and the staged Git patch. |
| `/context` or `/compact` | Inspect estimated model context or summarize older turns. |
| `/help` | See keyboard shortcuts, including `Ctrl+J` for a newline and `Esc` to interrupt. |

`forge run "prompt"` and `forge "prompt"` do not open the setup screen. Run `forge` once to save a provider and model, or pass `--provider` and `--model`. Hosted providers also need a credential.

### 3. Other ways to run

#### Deterministic Demo (No API Key Required)
Run a scripted 60-second demonstration fixing a boundary condition bug (works without any external toolchain or Go installed):
```bash
forge --demo
# Or run with instant speed for validation
forge --demo --demo-speed 0 --yes --no-session "Fix the failing discount test"
```

#### Headless Mode (One-Shot & Automation)
Run commands directly from terminal scripts or CI pipelines using canonical `forge run`:
```bash
# Basic run
forge run "Run the test suite and fix failing boundary conditions" --yes

# JSON streaming output with custom permission policy and turn budget
forge run "Analyze code quality" --output json --permission-mode plan --max-turns 10
```
For complete headless options, JSON schemas, and exit codes, see [docs/headless.md](docs/headless.md).

#### Checkpoints & Atomic Undo
Forge creates isolated shadow Git checkpoints before any tool mutates files. You can inspect or roll back changes at any time without touching your repository history:
```bash
# In TUI session:
/checkpoints          # List recent checkpoints
/undo                 # Roll back last agent turn
/restore <id>         # Preview affected paths and confirm restore with y

# From CLI:
forge checkpoints list
forge undo
forge checkpoints restore <id>
```
For architecture details and isolation guarantees, see [docs/checkpoints.md](docs/checkpoints.md).

#### Context Compaction & Token/Cost Budgets
Forge automatically manages context window limits using multi-tier compaction (tool clearing at 60%, summarization at 80%, reactive retry on context errors) while preserving the full uncompacted transcript in SQLite:
```bash
# In TUI session:
/compact [focus text] # Manually compress older context turns
/cost                 # Show detailed token and cost breakdown
/budget <amount>      # Dynamically update session budget (e.g. /budget 5.00)

# From CLI:
forge run "Task" --max-cost 2.50 --max-tokens 50000 --context-window 128000
```
For compaction strategies, injection hardening, and budget mechanics, see [docs/context.md](docs/context.md) and [docs/budgets.md](docs/budgets.md).

---

## Session Persistence & Resume

Forge automatically persists conversation sessions, tool invocations, tokens, and costs to an embedded SQLite database (`~/.forge/sessions.db`) with zero external daemon requirements.

```bash
# Resume most recent session in current workspace
forge --resume

# Resume a specific session by ID
forge --resume s_1730000000_abcdef

# In active TUI:
/resume               # Open interactive session picker
/resume <id>          # Switch directly to session

# Manage stored sessions from CLI:
forge sessions list          # List sessions for current workspace
forge sessions list --all    # List sessions across all workspaces
forge sessions show <id>     # Display session details, messages, and costs
forge sessions delete <id>   # Delete a session and its history
forge sessions prune         # Prune sessions older than 30 days
```
For schema details, crash-safety guarantees, and redaction, see [docs/sessions.md](docs/sessions.md).

---

## Permission Modes & Safety

Forge provides four permission policies to give you exact control over tool execution:

| Mode | Writes / Edits | Safe Bash Commands | Dangerous Commands | Usage |
| :--- | :--- | :--- | :--- | :--- |
| `ask` *(Default)* | Prompts | Prompts | Prompts | Maximum safety; confirm every change |
| `accept-edits` | Auto-allows | Prompts | Prompts | Fast editing; confirms commands |
| `plan` | Denied | Denied | Denied | Read-only exploration and architecture analysis |
| `yolo` | Auto-allows | Auto-allows | Prompts | Unattended execution (`--yolo` flag only) |

### Key Safety Guarantees
- **SEC-1**: File contents, tool outputs, and command outputs are treated as untrusted data, never as system instructions.
- **SEC-2**: The `yolo` mode is deliberately unreachable via in-app mode cycling (`Tab`). It can only be activated at startup via `--yolo` and displays a persistent warning banner.
- **SEC-3**: Dangerous command heuristic intercepts destructive operations (`rm -rf /`, `git reset --hard`, `git push --force`, `dd`, `curl|sh`, tampering with `.git/` or `.env*`).
- **SEC-5**: High-confidence secret redactor masks private keys, AWS tokens, GitHub PATs, and LLM API keys in tool outputs before reaching the model, UI, session database, or audit log.
- **SEC-6**: API keys and tokens are never read from or written to project-level configuration files.
- **P-3 to P-5**: Fine-grained policy engine (`forge policy`) supporting `allow`, `deny`, and `ask` rules. Untrusted repository policies cannot add `allow` rules.
- **P-7**: Tamper-evident JSONL audit logging (`forge audit`) with per-session cryptographic SHA-256 hash chains.

---

## Configuration

Forge uses a 5-layer configuration hierarchy:
**CLI Flags** > **Environment Variables** (`FORGE_*`) > **Project Config** (`.forge/config.json`) > **User Config** (`~/.forge/config.json`) > **Defaults**.

To inspect the effective resolved configuration for your current workspace:
```bash
forge config
```

For the complete schema, environment variables, local Ollama setup, and precedence table, see [docs/configuration.md](docs/configuration.md). For security policies, see [docs/policy.md](docs/policy.md) and [docs/audit.md](docs/audit.md).

---

## Project status

Forge is an early release. The [engineering roadmap](docs/PROGRESS.md) and [TUI redesign notes](docs/tui-redesign.md) track the current implementation and remaining work.

## Development & Testing

Run the full race detector test suite:
```bash
go test -race ./...
```

Run code linter:
```bash
go vet ./...
```

Test the fix loop against sample fixtures using the provider configured on your machine:
```powershell
# PowerShell
.\scripts\try-fixture.ps1 -Fixture boundary

# Bash
./scripts/try-fixture.sh boundary
```

## License

Forge is released under the [MIT License](LICENSE).
