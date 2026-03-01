# qmdx

Robust QMD query wrapper for manual memory testing.

## What it does

- Expands one query into multiple variants (full text, keywords, short tokens, quoted short tokens)
- Runs both `qmd query` and `qmd search`
- Merges results with Reciprocal Rank Fusion (RRF)
- Outputs JSON only

## Build

```bash
cd /home/je/workspace/qmdx
make build
```

## Install (local user)

```bash
cd /home/je/workspace/qmdx
make install
```

This installs to `~/.local/bin/qmdx`.

## Usage

```bash
qmdx search "what is sb"
qmdx search "I was wondering if we could use qmd on my sb as well?"
```

## Flags

- `--collection` (default: `memory-root-main` or `$QMD_COLLECTION`)
- `--qmd-bin` (default: `$QMD_BIN` or `/home/je/.nvm/versions/node/v22.22.0/bin/qmd` if present)

## Notes

`qmdx` auto-sets QMD XDG env vars if missing, pointing to OpenClaw state:

- `XDG_CONFIG_HOME=$OPENCLAW_STATE_DIR/agents/main/qmd/xdg-config`
- `XDG_CACHE_HOME=$OPENCLAW_STATE_DIR/agents/main/qmd/xdg-cache`

with fallback `OPENCLAW_STATE_DIR=~/.openclaw`.
