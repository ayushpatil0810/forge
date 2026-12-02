# LLM Providers Guide

Forge supports both hosted cloud providers (OpenAI, Anthropic, Google Gemini) and local, open-weight model runtimes (Ollama, LM Studio).

---

## Verification Status

| Provider | Verification Status | Notes |
|---|---|---|
| **OpenAI** | **Live-Verified** | Fully tested with real network calls (chat, tools, bash fix loop). |
| **Anthropic** | **Experimental** | Fully implemented and contract-tested; not live-verified against live API. |
| **Google Gemini** | **Live chat verified** | A headless chat request passed with Gemini 2.5 Flash. Tool calls are contract-tested. |
| **Ollama** | **Contract-Tested** | Local runtime via loopback; contract-tested with single-chunk tool calls and omitted usage handling. |
| **LM Studio** | **Compatible server verified** | Live chat passed through the LM Studio adapter with Qwen served by llama.cpp. The LM Studio app check is pending. |

---

## First launch

Run `forge` with no arguments. The terminal opens setup when the provider or model is missing, or a hosted provider needs credentials:

1. Choose a provider.
2. Paste an API key. Hosted keys are saved in the OS keychain. Ollama and LM Studio skip this step.
3. Type the exact model ID from your provider. Optionally add a custom endpoint, context window, and prices, then press Enter to save.

Forge saves the active selection and adds the model to your list in `~/.forge/config.json`. Credentials stay in the OS keychain.

| Command | What it does |
| :--- | :--- |
| `/settings` | Add a model or edit a saved model, its endpoint, and metadata. Use the credential step to replace or remove a stored key. |
| `/models` | Pick a saved model with its provider and endpoint, or add a model. |
| `/model <id>` | Switch to that model ID without leaving the chat. |
| `/provider` | Show the supported providers and which one is active. |
| `/provider <name>` | Pick a saved model for that provider. To switch directly, use `/provider <name> <model ID>`. |
| `/auth` | Show whether each provider has a saved key. Keys are masked. |

Type `/` in chat to see commands, then type a prefix to filter. Use the arrow keys to move, Enter to run, Tab to complete, and Esc to close. Press Esc on the first setup step to enter the chat before saving a model. The next message opens setup again.

`forge run` and `forge <prompt>` do not open this screen. They use the saved provider, model, and key. A missing key there exits with an error.

## Credential Management

Forge stores API keys in the OS keychain. The setup screen and `forge auth login` both write there. Keys are not stored in project config.

### Resolution Precedence

When connecting to a provider, Forge resolves the API key in the following strict order:

1. **Environment Variable**: Provider-specific environment variable:
   - `OPENAI_API_KEY`
   - `ANTHROPIC_API_KEY`
   - `GEMINI_API_KEY` (or `GOOGLE_API_KEY`)
2. **OS Keychain**: Secure credential store using the OS keyring (`zalando/go-keyring`):
   - Windows Credential Manager
   - macOS Keychain
   - Linux Secret Service (via D-Bus)
3. **Consented File (Linux Only)**: If the OS keyring is unavailable (such as headless Linux environments or CI containers), keys can be stored in `~/.forge/credentials.json` with strict POSIX mode `0600` permissions. This fallback strictly requires explicit consent (`--allow-plaintext-key-file` or interactive `[y/N]` prompt) with an on-screen disclosure that keys are stored unencrypted. It is never supported or created on Windows or macOS.
4. **None**: For local servers (`ollama`, `lmstudio`), no key is required.

> **Security Note:** Passing API keys via command-line flags (`--api-key`, `--openai-api-key`, etc.) is completely disabled to prevent credential leakage into process tables and shell history. Any flag containing `key` carrying a secret exits immediately with code 2 and a hint to use `forge auth login`.

### OS Keychain Implementation Facts & Limitations

- **macOS (`zalando/go-keyring`)**: On macOS, `go-keyring` invokes `/usr/bin/security add-generic-password -s <service> -a <user> -w <secret>`. Because the secret is passed via the command-line argument `-w <secret>`, it is briefly visible in the OS process table (`ps aux` / `sysctl`) to other processes running under the same user ID during the invocation window. This is a known upstream limitation of `go-keyring`.
- **Windows Credential Manager**: Windows Credential Manager (`CredWrite`) enforces a maximum credential blob size of 2,512 bytes (`CRED_MAX_CREDENTIAL_BLOB_SIZE`, historically 512 bytes). Standard API keys (typically 40–160 bytes) fit with ample headroom, but very large custom tokens or certificates exceeding 2,512 bytes will fail with Win32 error 1783 (`ERROR_INVALID_PARAMETER`).

### CLI Auth Commands

Manage stored credentials directly from the command line:

```bash
# Check status of all provider credentials (keys are safely masked)
forge auth status

# Interactive login to store a provider key into the OS Keychain
forge auth login openai
forge auth login anthropic
forge auth login gemini

# Login reading key directly from standard input (useful for scripts)
cat api_key.txt | forge auth login openai --with-key

# Remove a stored key from the keychain/file
forge auth logout openai
```

During `forge auth login`, Forge executes a non-destructive connection probe against the provider's API endpoint to verify the key before saving it.

---

## Choosing a model

Type the model ID yourself. Forge does not show a list of models during setup, `/settings`, or `/models`.

Copy the ID from the provider that issued your key:

- OpenAI: [platform.openai.com/docs/models](https://platform.openai.com/docs/models)
- Anthropic: [docs.anthropic.com](https://docs.anthropic.com/en/docs/about-claude/models)
- Gemini: [ai.google.dev](https://ai.google.dev/gemini-api/docs/models/gemini)
- Ollama: the name you pulled, such as the tag printed by `ollama list`
- LM Studio: the ID shown by the local server

If you saved a context window for the model, `/model <id>` checks the current conversation against it. A conversation over the window is refused, and one over 80% of the window shows a warning. Any other ID is accepted. Cost for an unknown ID is shown as `n/a`.

A fresh headless run needs an explicit provider and model. Set `FORGE_PROVIDER` and `FORGE_MODEL` or pass `--provider` and `--model`.

### Local servers

| Provider | Endpoint Forge uses | API key |
| :--- | :--- | :--- |
| Ollama | `http://127.0.0.1:11434` | None |
| LM Studio | `http://127.0.0.1:1234/v1` | None |

Local turns show `(local)` in the status bar instead of a dollar cost.

---

## Security & Cleartext Warnings

When using custom endpoints (`--base-url` or `base_url` in config), Forge validates the protocol and host:
- Local loopback URLs (`http://127.0.0.1:*`, `http://localhost:*`) are permitted over cleartext HTTP.
- Non-loopback URLs over cleartext HTTP emit a prominent warning alerting to potential credential and payload interception risks.
- Project-level `.forge/config.json` files are explicitly forbidden from overriding `base_url`, `shell`, `yolo`, or credentials.
