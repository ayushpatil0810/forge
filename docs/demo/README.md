# Forge Demo Recording

[`demo.gif`](demo.gif) shows the scripted offline scenario captured from Forge’s Windows TUI. The demo replays provider responses and test output, and applies the edit to an actual disposable fixture.

## Recording the Demo

Run via Makefile:
```bash
make demo-gif
```

Or build Forge and run [Charm VHS](https://github.com/charmbracelet/vhs) from the repository root:
```bash
make build
vhs docs/demo/demo.tape
```

The output will be rendered to `docs/demo/demo.gif`.

## Demo Flags & Simulation Speed

Forge's `--demo` flag runs a deterministic simulation of the autonomous fix loop. It needs Git 2.32 or newer for checkpoints and runs without Go or API keys.
- `--demo`: Launches the boundary-condition fix simulation.
- `--demo-speed <float>`: Multiplier for keystroke and streaming delays:
  - `1.0` *(default)*: Realistic typing pace suitable for recordings and interactive previews.
  - `0.5`: 2x faster execution.
  - `0` or `0.0`: Instant execution (used by CI and automated test suites).

Example instant execution for verification:
```bash
forge --demo --demo-speed 0 --yes --no-session "Fix the failing discount test"
```

## Prerequisites

### Windows
Install VHS and its dependencies using `winget` or `scoop`:
```powershell
# Using winget
winget install charmbracelet.vhs
winget install Gyan.FFmpeg
winget install ttyd

# Or using scoop
scoop install vhs ffmpeg ttyd
```

### macOS
```bash
brew install vhs ffmpeg ttyd
```

### Linux (Ubuntu/Debian)
```bash
sudo mkdir -p /etc/apt/keyrings
curl -fsSL https://repo.charm.sh/apt/gpg.key | sudo gpg --dearmor -o /etc/apt/keyrings/charm.gpg
echo "deb [signed-by=/etc/apt/keyrings/charm.gpg] https://repo.charm.sh/apt/ * *" | sudo tee /etc/apt/sources.list.d/charm.list
sudo apt update && sudo apt install vhs ffmpeg ttyd
```
