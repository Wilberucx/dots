# dots

dotfile manager — declarative, symlink-based, yours.

> **Versión en español**: [README.es.md](README.es.md)

## Install

### Stable (recommended)

```bash
curl -fsSL https://raw.githubusercontent.com/Wilberucx/dots/main/install.sh | bash
```

Zero dependencies — just curl or wget. Downloads the pre-built Go binary from GitHub Releases and installs to `~/.local/bin/dots`.

### Via Go

```bash
go install github.com/Wilberucx/dots/cmd/dots@latest
```

Requires the Go toolchain.

### Development

```bash
cd ~/Work/dots
go build -o /tmp/dots ./cmd/dots/
/tmp/dots --help
```

## Mental Model

```
modules declare files  →  dots builds a plan  →  dots applies the plan
```

1. Each **module** (a directory in your repo) declares files to symlink
2. `dots` **resolves** those declarations into a **Plan** (what gets created, backed up, or skipped)
3. `dots link` **applies** the plan transactionally with rollback on failure

Everything flows from this model. `dots status` shows the current state, `dots plan` shows what would happen, and `dots link` executes it.

## Setup

```bash
cd ~/dotfiles
dots init
dots link
```

That's it. Two commands and your dotfiles are linked.

---

## Commands

| Command             | Description                                        |
| ------------------- | -------------------------------------------------- |
| `dots init`         | Initialize repo — creates `init.lua` or `.dots/config.yaml` |
| `dots link`         | Create symlinks for all modules                    |
| `dots plan`         | Show what `dots link` would do without modifying   |
| `dots unlink`       | Remove symlinks                                    |
| `dots status`       | Show link state grouped by status                  |
| `dots list`         | List modules or backups with filters               |
| `dots edit`         | Open module folder or config file in $EDITOR       |
| `dots adopt <paths...>` | Import files or whole config trees into the repo (`-m`, `--as`, `--to`/`--into`, `--exclude`, `--ignore`, `-y`, `--dry-run`) |
| `dots install`      | Install dependencies from config files             |
| `dots doctor`       | Deep health check for your dotfiles setup          |
| `dots backup`       | Git commit and optional push                       |
| `dots backup run`   | Run a backup — git add, commit, and optional push  |
| `dots backup list`  | List recent backups from git history               |
| `dots backup diff`  | Show diff since last backup or a specific ref      |
| `dots completion`   | Generate shell completion scripts (bash/zsh/fish/powershell) |
| `dots version`      | Show version                                        |

## Quick examples

```bash
# Link everything
dots link

# Link specific modules
dots link -m Zsh -m Nvim

# Check what's linked
dots status

# Filter by state
dots status --state unlinked

# Filter by type
dots status --type editor

# Deep health check
dots doctor

# Import an existing config
dots adopt -m Zsh ~/.zshrc

# Adopt a whole app config tree non-interactively
dots adopt -m App -y ~/.config/app --exclude cache --ignore '/App/cache/'

# Preview without touching anything
dots adopt -m App --dry-run ~/.config/app

# Install all dependencies
dots install

# Install only from one module
dots install -m Zsh

# Preview without executing
dots link --dry-run
dots plan

# List modules
dots list
dots list --variant

# Edit a module
dots edit Zsh
dots edit Nvim --config   # open config file directly

# Backup
dots backup run
dots backup list --limit 5
dots backup diff --ref HEAD~3

# Machine-parseable output
dots status --porcelain
dots status --format json
dots plan --porcelain
dots plan --format table

# Shell completions
dots completion bash > /etc/bash_completion.d/dots
```

---

## Flags

| Flag                 | Description                                                                       |
| -------------------- | --------------------------------------------------------------------------------- |
| `-m / --module`      | Filter by module name (repeatable)                                                |
| `-t / --type`        | Filter by module type (repeatable)                                                |
| `-s / --state`       | Filter by state: `linked`, `unlinked`, `broken`, `missing`, `unsafe` (repeatable) |
| `-f / --format`      | Output format: `default`, `table`, `json`, `porcelain` (`status`, `plan`)        |
| `--backups`          | Show only mappings with .orig backup files (`status`, `list`)                     |
| `--linked`           | Show linked modules (solo para `list`)                                            |
| `--unlinked`         | Show unlinked modules (solo para `list`)                                          |
| `--broken`           | Show broken modules (solo para `list`)                                            |
| `--force`            | Overwrite existing symlinks in conflict (`link`, `plan`)                          |
| `--variant`          | Select variant for modules with multiple variants (`link`, `list`, `plan`)        |
| `-i / --interactive` | Interactively select modules to link/unlink (`link`, `unlink`)                    |
| `-y / --yes`         | Skip confirmation prompt (`install`)                                              |
| `-m / --message`     | Commit message (`backup run`)                                                     |
| `--ref`             | Git ref to compare against HEAD (`backup diff`) — default: `HEAD~1`               |
| `-n / --limit`      | Number of backups to show (`backup list`) — default: 10                            |
| `--no-push`         | Skip push to remote after commit (`backup run`)                                   |
| `--no-sync`         | Skip remote sync check (`backup run`)                                              |
| `--no-verify`       | Skip git hooks during commit (`backup run`)                                       |
| `-C / --config`      | Edit the module's config file (`dots.lua`/`path.yaml`) instead of the folder (`edit`) |
| `--porcelain`        | Machine-parseable tab-separated output (`status`, `plan`) — overrides `--format`  |
| `--hints`            | Show migration hints (YAML → Lua) (`doctor`) — default: true                      |
| `--dry-run`          | Preview without executing                                                         |
| `--no-hints`         | Suppress migration hints from the syntax checker (persistent)                     |

---

## init.lua Configuration

Default behaviors can be customized via `init.lua` at the root of your repo.
All fields are optional.

```lua
-- ~/dotfiles/init.lua
return {
  name = "user/dotfiles",

  -- Default output format per command
  -- CLI flags (--format, --porcelain) always override these settings
  output = {
    status = "table",     -- "default" | "table" | "json" | "porcelain"
    plan   = "json",      -- "default" | "table" | "json" | "porcelain"
  },
}
```

See [Lua Syntax Reference](docs/lua-syntax.md) for the full configuration guide.

---

## Conflict resolution

| Situation                        | Behavior                              |
| -------------------------------- | ------------------------------------- |
| File exists, not a symlink       | Creates `.orig` file, then links     |
| Symlink exists, points elsewhere | Replaces with correct symlink         |
| Symlink already correct          | Skips — already linked                |
| `.orig` file already exists      | Blocks — manual intervention required |

---

## Design Principles

- **Single binary** — zero runtime dependencies, installable via curl | bash
- **Symlink-based** — dotfiles stay in your repo, symlinked to their destinations
- **Dry-run first** — every mutating command supports `--dry-run` to preview before executing
- **No hidden writes** — no writes outside requested commands; all changes are explicit and transactional
- **Lua primary, YAML legacy** — new configs use `dots.lua`; `path.yaml` is supported but **deprecated**
- **YAML removal planned for v0.20.0** — migrate to Lua before then
- **Plan abstraction** — the resolver produces a Plan that is shared across commands for consistency

## Documentation

### Lua (recommended)

- [Lua syntax reference](docs/lua-syntax.md) — `init.lua` / `dots.lua` configuration
- [Plugin system](docs/lua-syntax.md#7-plugin-system) — extending dots with Lua scripts

### Legacy YAML (⚠️ Deprecated — remove in v0.20.0)

- [path.yaml reference](docs/path-yaml-reference.md) — module structure, dependency types
- [Schema v3](docs/schema-v3.md) — current schema specification
- [Dependencies](docs/dependencies.md) — dependency types (git, binary, package)

---

## Git Workflow

```
main  ← stable, tagged releases
dev   ← active development
```

```bash
# Start working
git checkout dev

# Release
git checkout main
git merge dev
# Update version
git tag v0.x.x
git push origin main --tags
```
