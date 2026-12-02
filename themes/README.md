# Forge Themes

Forge supports customizable semantic color themes for its interactive terminal interface (`T-8`, `T-11`).

## Available Built-In Themes

- `forge-dark`: Forge Dark, the default for new and unset configurations.
- `forge-light`: Forge Light.
- `dark`: The original Catppuccin-inspired dark palette.
- `light`: The original light palette.
- `catppuccin-mocha`: Authentic Catppuccin Mocha theme.
- `tokyo-night`: Celebrated Tokyo Night colorway.
- `auto`: Selects Forge Dark or Forge Light based on the terminal background.
- `monochrome`: Strips ANSI color codes for accessibility or dumb terminals (`NO_COLOR`).

## Selecting a Theme

Theme precedence from highest to lowest is CLI, environment, project config, user config, and the built-in default. Existing explicit theme names keep their palettes. Select `dark` or `light` to return to an original palette.

Forge uses the terminal's detected color profile. `NO_COLOR` and `TERM=dumb` select monochrome. Terminal emulators control font selection. JetBrains Mono is the recommended terminal font.

Via CLI flag:
```bash
forge --theme tokyo-night
```

Via environment variable:
```bash
export FORGE_THEME=tokyo-night
```

Via configuration file (`~/.forge/config.json` or `.forge/config.json`):
```json
{
  "theme": "tokyo-night"
}
```

## Theme Schema

All themes define semantic tokens in a JSON format:

| Token | Description |
| :--- | :--- |
| `name` | Unique theme identifier |
| `is_dark` | Boolean flag indicating whether the theme has a dark background |
| `background` | Terminal canvas background color |
| `foreground` | Primary text content color |
| `primary` | User prompts, active indicators, and focus highlights |
| `secondary` | Auxiliary metadata, badges, and accents |
| `accent` | Highlighted keywords and emphasis |
| `muted` | Subtle captions, timestamps, and dim info |
| `error` | Failure indicators, alerts, and destructive actions |
| `success` | Passed checks, approved actions, and completions |
| `warning` | Cautions, dangerous command warnings, and rate limit notices |
| `border` | Card and modal borders |
| `surface`, `raised` | Optional Forge surfaces for code, output and selected rows |
| `checkpoint` | Optional checkpoint and syntax keyword color |
| `diff_added_bg`, `diff_removed_bg` | Optional backgrounds for unified diff lines |
| `glamour_style` | Markdown renderer style (`dark` or `light`) |
