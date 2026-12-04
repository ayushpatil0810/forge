# Forge branding integration

The implementation started from `main` at `2616059`. The production Go module uses its existing Bubble Tea viewport and composer, Lip Gloss renderer, Glamour and Chroma syntax rendering, and typed `Session` and `Event` interfaces. The asset files under `assets/branding/` and `website/assets/` came from the kit's `active/` directory. The local kit is Git-ignored.

## Implementation

- `themes/` and `internal/tui/theme.go` define the Forge palettes and map them onto prompts, selections, status, tools, code, diffs, permissions, and checkpoints. Forge Dark is the default. `auto` detects the terminal background and chooses a Forge palette. Explicit legacy palettes and configuration precedence are preserved. The pinned Glamour version renders Chroma code fences in ANSI 256 colors. ANSI 16 retains code text and Markdown structure.
- `internal/tui/` displays the Forge ASCII banner at startup, with a compact anvil or plain wordmark when space is limited. Provider setup, masked keys, saved models, session history, settings, and slash commands retain their existing entry points. The TUI displays checkpoint IDs and files from `CheckpointCreated`, request IDs and paths from `ApprovalRequested`, and results from the existing tool events. The diff preview shows up to 25 diff lines and reports when more lines are available.
- Enter submits or selects, Alt+Enter adds a newline, Ctrl+O toggles tools, and Esc cancels streaming or dismisses the active prompt. Tab cycles the permitted modes with an empty composer. The status remains explicit while YOLO is active, including when a picker or setup screen is open. Redirected invocations without a prompt exit with guidance to use `forge run`.
- `README.md` uses the kit's light and dark banners. The release configuration includes those files so the archived README can resolve them locally. `website/` is a static landing page and documentation with a labeled browser-only simulation. Provider verification wording follows the current repository documentation.

## Acceptance results

| ID | Result | Evidence |
| --- | --- | --- |
| A01 | PASS | All 27 copied assets match their canonical files byte for byte. The original TUI banner used the kit's ASCII exports. |
| A02 | BLOCKED | The 16, 32, 64 and 256 px icons were inspected visually and ICO/ICNS files decoded. Native packaging checks need the target OS and an icon-bearing package. |
| A03 | BLOCKED | Source-color contrast tests pass for text, selection, permission focus and diff pairs. Terminal emulator palette overrides need native checks. |
| A04 | PASS | Theme loading and layered config tests cover Forge palettes, legacy names, optional themes, CLI flags, environment and saved config. |
| A05 | PASS | TUI rendering tests cover truecolor, ANSI 256, ANSI 16, `NO_COLOR` and `TERM=dumb`. The non-TTY smoke test produced no ANSI. A real TTY still uses Bubble Tea's cursor and screen controls. |
| A06 | PASS | Layout tests cover 5, 19, 30, 40, 70 and 80 columns and short heights. A Windows ConPTY startup capture verifies the 80-column path. |
| A07 | PASS | TUI tests cover wide glyphs, combining marks, multiline paste across resize and approval viewport scrolling. |
| A08 | PASS | Mock/demo and TUI tests cover streaming, interruption, tool state and Ctrl+O. The demo ran on disposable workspaces. |
| A09 | PASS | The Windows CLI build's offline fixture smoke test edited the workspace, listed real checkpoints, restored files byte for byte by undo and by checkpoint ID, and preserved Git HEAD. TUI tests assert the real diff and checkpoint fields. |
| A10 | PASS | Permission and TUI tests cover mode cycling, denial and cancellation. The YOLO warning survives narrow layout and setup. |
| A11 | BLOCKED | Permission and policy suites pass. Three existing filesystem tests cannot create a hardlink or junction in the Windows sandbox. |
| A12 | BLOCKED | Mocked hosted setup and local routing tests pass, including masking, keychain abstraction, and exact model IDs. Live providers and native keychain enrollment were not exercised. |
| A13 | PASS | Session resume, usage, cost and budget regressions pass in the TUI, session and CLI suites. |
| A14 | PASS | Offline text, JSON and stream-json smoke tests had no startup banner or ANSI. Existing CLI exit-code regressions pass. |
| A15 | FAIL | Windows unit and race runs still report baseline failures described below. Vet, formatting on changed Go files, tidy, release config and all six target builds pass. |
| A16 | BLOCKED | Both README banner files match the kit and local paths resolve. GitHub rendering and live release and Actions badge destinations were inaccessible in this environment. |
| A17 | PASS | Chromium rendered both pages at 320, 768 and 1440 px in both themes. No horizontal page overflow. Skip link, keyboard focus, docs navigation and theme color pairs were checked. |
| A18 | PASS | Chromium checks cover system theme changes, persistence across pages, clipboard and fallback, reduced motion, keyboard activation, and demo reset. |
| A19 | BLOCKED | Site commands were compared with the CLI and repository docs. Public GitHub destinations and the deployment domain's absolute social metadata still need verification. |
| A20 | PASS | The branding diff is on the `codex/forge-visual-identity` review branch. The master kit and local verification artifacts stay outside the commit. Deployment and release still require owner approval. |

The full local commands were `go test ./...`, `go test -race ./...`, `go vet ./...`, `go mod tidy -diff`, `goreleaser check`, and `CGO_ENABLED=0 go build -o <output> ./cmd/forge` for Windows, Linux and macOS on amd64 and arm64. Windows tests used Go 1.27.3, a short temporary path and Git long-path support. Race tests used the installed w64devkit GCC after MinGW failed to start. The Linux and macOS binaries were cross-built. The remote CI matrix was not run.

Both full suites still hit the same seven baseline cases. `TestScripted50TurnConversation_CrossingTiers`, `TestSlice7_UndoExitCheck/GitWorkspace`, `TestAuditRequiredAndOptional`, and `TestUserRepoUntouched` failed before and after. The same is true of the three filesystem setup cases `TestReadFile_AliasToCredentialIsProtected`, `TestWriteFile_JunctionOrSymlinkDoesNotEscape`, and `TestResolveInRoot_CallerSpellingOfRoot`. One additional unit run timed out in `TestBashTool_ParametersAndStdin` while other checks were running. The test passed on its own.

The PowerShell fixture runner has an existing parser error at `$tempDir:`. The Bash runner selects the configured live provider. The offline smoke test used the built-in demo fixture and verified the on-disk edits, checkpoint restores and machine output directly. The provider matrix in the docs reports prior recorded verification.

## Migration, rollback and publication

Leave an existing theme setting as-is, or choose `--theme forge-dark` or `--theme forge-light`. To return to the original visual palette, select `dark` or `light`. Before rolling back the binary, replace any explicit `forge-dark` or `forge-light` setting with the corresponding original name. A code rollback needs only the branding diff. No stored sessions or credentials need migration.

For public hosting and the GitHub social preview, follow the [website handoff](../website/README.md). Publication requires owner approval.
