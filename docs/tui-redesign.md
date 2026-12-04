# Forge terminal redesign

## Architecture and inventory

| Layer | Existing responsibilities |
| --- | --- |
| `cmd/forge` | Cobra installation entry point, flags, demo, headless runs, startup configuration, workspace and Git detection, startup resume, policy and audit commands. |
| `internal/tui` | Bubble Tea alternate screen, Bubbles composer and viewport, Lip Gloss themes, Glamour markdown, setup wizard, model and session pickers, tool cards, approval cards, slash commands. |
| `internal/config`, `internal/credentials` | Defaults, user and trusted project configuration, environment overrides, explicit flags, provider profiles, saved model metadata and OS keychain access. Environment keys keep their documented precedence. |
| `internal/llm` | Anthropic, OpenAI and compatible endpoints, Gemini, Ollama, LM Studio and the scripted demo. Provider adapters normalize streaming and errors. Context and pricing come from actual provider metadata, configured overrides or the existing catalog where available. |
| `internal/agent` | An asynchronous session contract shared with headless mode. A turn sends history, receives stream events, requests approvals, executes tools, accounts for usage, manages context and emits one terminal event. |
| `internal/tools`, `internal/permission`, `internal/policy`, `internal/audit` | Workspace file reads and edits, glob, grep, directory listing and shell. Policy floors, permission modes, scoped approvals, output limits, redaction and audit records. |
| `internal/session`, `internal/checkpoint` | SQLite transcript, model and usage metadata, workspace-bound resume without executing old tools, and a separate shadow Git repository for workspace snapshots and pre-restore recovery. |

The supported journey starts in the project directory with `forge`. Startup loads configuration, resolves the provider and credentials, prepares the workspace and session, then opens the chat, setup or resume picker. Enter sends a prompt as an agent turn. Approvals suspend tool execution until the user responds. File edits can create checkpoints. The TUI consumes events and persists the transcript while the engine owns execution. Exiting closes the session and restores the terminal. Resume loads persisted history and validates the workspace binding.

## Audit and acceptance criteria

| Priority and audience | Current behavior and impact | Proposed behavior and acceptance |
| --- | --- | --- |
| P0 · Interrupted run | Escape clears streaming before the engine finishes. Late tokens can make the display appear active again. | Show an explicit stopping state and keep commands that change sessions or models unavailable until the terminal event. Test late tokens and repeated cancellation. |
| P0 · Draft and paste | A skipped setup clears the first unsent prompt. Splash, picker and prompt key handling diverge. A pasted slash command can be mistaken for deliberate command input. | Keep drafts through setup and pickers. Bracketed paste inserts literal text, never operates approvals or triggers an application command. |
| P0 · Checkpoint recovery | `/undo` and `/restore` write immediately, although an older snapshot can include unrelated changes. | Require an explicit restore decision and explain workspace scope, pre-restore recovery and external effects. Keep existing Git safeguards and report recovery failures. |
| P1 · Cloud and local setup | Every provider gets the same sequence and the same form. The application can claim a local server is ready just because it needs no key. | Skip the key step for local providers, expose the endpoint early, offer discovery and explain whether a credential is present or a connection has actually been checked. Manual model IDs remain available. |
| P1 · Frequent model switching | Saved choices mix provider and model IDs with no search. Only `/model` checks context size. Selecting a saved model changes defaults. | Add searchable choices, label routing and use one context check for all activation paths. Provide an explicit settings path for saving defaults. |
| P1 · Feature discoverability | Slash completion lists names without explanations. No searchable entry point exists while drafting. | Use a shared action registry, `Ctrl+K`, `/` and `/help`. Access model, provider, session, context and recovery actions without replacing the draft. |
| P1 · Session recovery | Session rows lead with IDs, and resume failures dismiss the picker. | Surface titles first, allow search and keep errors in the picker so the user can make another choice. |
| P1 · Large repositories | Tool output can push the reader back to the bottom. User and assistant roles are hard to distinguish and Git changes have no independent review surface. | Keep the viewport anchored while reviewing. Label conversation roles, keep tool activity collapsed by default, and distinguish workspace diffs from attributable tool edits. |
| P2 · Terminal and configuration | The welcome box repeats the status bar. Warnings and menus compete for a fixed height. | Use a single transcript, consistent text labels and a fixed composer. Give status, warnings and overlays an explicit row budget. Preserve theme and headless behavior. |

## Interaction and implementation plan

Keep the alternate screen for stable prompt placement, resizing, scrollback within the viewport and approval focus. Bubble Tea owns routing and focus, while the existing engine and stores remain the source of truth. Use existing theme roles for headings, selection, muted metadata, errors and warnings. Plain labels and a selection marker carry meaning when color is disabled. Make Git provenance explicit and keep context numbers labeled as estimates.

```text
You
Explain where startup loads the workspace settings.

Forge
…
  Completed: read_file cmd/forge/main.go

Ready · openai/model · ask · context unknown
> Ask Forge or type / for commands
Ctrl+K commands · Enter send · Ctrl+J newline
```

```text
Commands
> Search commands
  Switch model       /models
  Resume a session   /sessions
  Review changes     /diff
Enter run · Esc close
```

```mermaid
stateDiagram-v2
    [*] --> Setup: missing provider or model
    [*] --> Ready: configured
    Setup --> Ready: save or skip
    Ready --> Overlay: commands, models, settings, sessions
    Overlay --> Ready: select or cancel
    Ready --> Running: send prompt
    Running --> Approval: consequential tool
    Approval --> Running: allow or deny
    Running --> Stopping: Escape or Ctrl+C
    Stopping --> Ready: terminal event
    Running --> Ready: completion or recoverable error
    Ready --> Ready: confirm and complete checkpoint restore
    Ready --> [*]: exit
```

1. Establish command routing, focus and input invariants; verify keyboard and cancellation in the TUI suite.
2. Improve the shell, provider setup, model activation, context, session search and error recovery; use a scripted demo and local HTTP fixtures.
3. Add workspace review and checkpoint confirmation; verify with disposable Git repositories and the existing policy and checkpoint suites.
4. Run repository tests, formatting, vet, race checks where the host supports them, and rendered snapshots across terminal sizes. Record unavailable live tests and remaining feature work here.

## Implementation status

| Workflow | Shipped behavior and verification |
| --- | --- |
| Command routing and composer | `Ctrl+K` and slash completion share the action names and handlers. The palette preserves the draft. Enter sends, `Ctrl+J` and supported Alt+Enter chords insert a newline, Alt+Up/Down recall prompts, PgUp/PgDn scroll, and bracketed paste enters literal content. Tests cover draft preservation, paste shielding, cancellation and resize. |
| Providers and models | Existing user configuration supplies the initial route. Setup recognizes available credentials and stores new ones in the OS keychain. Local setup automatically requests installed models, and `Ctrl+L` explicitly tests cloud or local endpoints. Tab selects the endpoint and `Ctrl+A` reveals optional metadata. Saved choices are searchable. `/settings` saves defaults and can remove inactive saved choices or stored credentials. Activation checks context and requests confirmation before changing the destination of an existing history. |
| Execution and approvals | Connecting, writing, running tools, approval, stopping and terminal results use distinct status text. The agent event stream defines cancellation completion. Manual compaction sends its own terminal event after all progress events. Approvals retain existing scopes and use explicit keys. Tool output has a bounded buffer and an expanded view. |
| Session recovery | `/sessions` searches within the workspace and preserves the picker on failure. `/new` uses the active route and starts a fresh transcript. Interactive messages use the engine’s IDs. SQLite saves each message with its tool records in one transaction, and resume synthesizes unresolved results without rerunning tools. Older session rows load through the same schema and migration path. |
| Context and review | `/context` displays an estimate and the number of model-visible messages. `/diff` shows successful Forge edits and any available approval patch, followed by the staged Git patch with separate provenance. The staged preview is limited to 64 KiB. |
| Checkpoints | Restore previews classify affected paths as additions, modifications or deletions. `y` applies the selected checkpoint only if the captured workspace snapshot still matches. The backend keeps the existing path checks and pre-restore recovery snapshot. A failure to update context after restoring files is shown separately. |
| Layout | The existing Forge palette and wordmark remain. Conversation roles, compact status, and command and recovery cues replace the boxed startup summary. Snapshot tests cover light and dark views at 60, 80 and 120 columns. Resize tests exercise smaller terminals and monochrome output. |

## Verification

On Windows, `go test -mod=readonly ./...`, `go test -mod=readonly -race ./...`, and `go vet -mod=readonly ./...` passed. The regular and race suites ran outside the filesystem sandbox for the Git cleanup, hard-link and junction checks. The Linux key-file mode and unavailable Win32 short-name tests used their existing skips. The built Forge executable returned its CLI help successfully.

Provider journeys used local HTTP fixtures for cloud authentication, model discovery and streamed replies. Session tests exercised durable tool links and interrupted recovery. Git fixtures covered staged patch provenance, a rejected stale checkpoint preview, and a confirmed restore. Live provider accounts and terminal emulators outside the Windows test environment remain unverified.

## Remaining work

- Cloud discovery reads the first model-list page. Manual model entry covers additional pages and providers whose compatible endpoint does not expose listing. A successful list request confirms the endpoint and credential can list models. Actual tool calling, reasoning support, prices and context limits still use existing provider evidence and overrides.
- `/diff` covers staged Git changes and observed Forge file operations. A full unstaged and untracked diff viewer needs a worktree read path that avoids external Git helpers and preserves explicit attribution. Checkpoint previews currently show affected paths. Hunk-level and side-by-side review remain future work.
- Session storage still identifies provider kind and model. Full historical endpoint identity and per-provider profile names need a schema change. Session deletion and pruning stay in the CLI. File and directory mentions, attachments, favorites, rename and fork are outside this implementation.
- The TUI has a shared command registry and bounded streaming/tool output updates. Very long transcripts still render through a single viewport and would benefit from profiling before adding virtualization.
- Checkpoint restore preserves a recovery snapshot and rechecks the workspace before applying changes. External processes can still modify files while a Git update is in progress. File restores cannot reverse external tool effects.

## Research

- OpenCode documents slash discovery, a dedicated palette, and several terminal newline bindings. Forge uses those interaction ideas with its own labels and state rules. [OpenCode TUI](https://opencode.ai/docs/cli/tui/)
- Claude Code documents contextual interrupt and recovery controls. Forge uses a checkpoint confirmation appropriate to its shadow repository. [Claude Code interactive mode](https://code.claude.com/docs/en/interactive-mode)
- Gemini CLI exposes the same session browser across startup and in-app resume. Forge keeps the existing shared picker and improves search and failed-selection recovery. [Gemini CLI sessions](https://github.com/google-gemini/gemini-cli/blob/main/docs/cli/session-management.md)
- Aider makes context and Git operations discoverable from its command list. LazyGit documents view-specific navigation. Forge uses a global discovery shortcut with contextual controls in its pickers. [Aider commands](https://aider.chat/docs/usage/commands.html) · [LazyGit keybindings](https://github.com/jesseduffield/lazygit/blob/master/docs/keybindings/Keybindings_en.md)
- Discovery uses each provider’s model-list API. Ollama and LM Studio expose OpenAI-compatible endpoints. [OpenAI models](https://platform.openai.com/docs/api-reference/models/list) · [Anthropic models](https://platform.claude.com/docs/en/api/models/list) · [Gemini models](https://aistudio.google.com/api-reference/models) · [Ollama compatibility](https://docs.ollama.com/api/openai-compatibility) · [LM Studio models](https://lmstudio.ai/docs/developer/openai-compat/models)
