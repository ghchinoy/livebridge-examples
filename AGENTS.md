# Agent Instructions

`livebridge-examples` is the companion external showcase and release-canary repository for [`github.com/ghchinoy/livebridge`](https://github.com/ghchinoy/livebridge) (`~/projects/livebridge`) and [`@ghchinoy/livebridge`](https://www.npmjs.com/package/@ghchinoy/livebridge).

- **Boundary between repos:**
  - `~/projects/livebridge` (`ghchinoy/livebridge`) owns the core Go switchboard, `livebridge/browser`, `@ghchinoy/livebridge` (+ `/lit`), Diátaxis docs, and 4 minimal CI-gated API recipes (`examples/01`–`04`).
  - `~/projects/livebridge-examples` (`ghchinoy/livebridge-examples`) owns full multi-framework external apps (`visual-concierge` Lit 3, `whiteboard-architect` Vanilla TS, `bilingual-coach` React 19, `pocket-briefing` Zero-Node Go, `antigravity-voice-desk` Lit 3 + Managed Agents) consuming published `proxy.golang.org` and `npmjs.com` releases with zero `go.work` or `replace` directives.
- **Release canary workflow:** Before publishing a new `livebridge` version, run `make use-tarball && make verify` here; after publishing to npm, run `make use-npm VERSION=<x.y.z> && make verify` so committed `package.json` files track the public npm release.

## UI Design System Guardrails (`@ghchinoy/lustrous-lit`)

Samples use [`@ghchinoy/lustrous-lit`](https://github.com/ghchinoy/lustrous-lit) for consistent, WCAG 2.1 AA light/dark UX **without obscuring `livebridge` as the primary subject**:

1. **`livebridge` First (Top-of-File Rule):** Every sample entry module must open with `livebridge` wiring (`LiveSessionController` / `LiveSession`, `WebmcpToolHost`, media capture, tool handlers) at the top of the file under `// ── 1. Livebridge Session, Media & Tool Wiring ──`, before `// ── 2. Lustrous UI Presentation ──`. Keep component-local CSS minimal (`≤ 35` lines, placed at the bottom) so readers never scroll past layout styling to reach `livebridge`.
2. **Zero Wrapper Abstractions Over `livebridge`:** Never hide `LiveSession`, `LiveSessionController`, `WebmcpToolHost`, or `session.transcript` inside custom UI wrapper components or cross-sample `../../shared/` modules. Every directory under `samples/` must remain standalone and copy-pasteable.
3. **Stack-Respecting Adoption (3 Tiers):**
   - **Lit 3 (`visual-concierge`, `antigravity-voice-desk`):** Full idiomatic Lustrous (`LustrousElement`, layout/control primitives, `@ghchinoy/lustrous-lit/theme.css` + `fonts.css`).
   - **Non-Lit Vite (`whiteboard-architect` Vanilla TS, `bilingual-coach` React 19):** Keep host code 100% idiomatic to Vanilla TS or React 19 (zero `LitElement` authoring); use `--lustrous-*` CSS tokens plus leaf `<lustrous-*>` custom elements where they remove inline style boilerplate.
   - **Zero-Node Go (`pocket-briefing`):** Preserve zero Node/npm dependencies; align embedded CSS custom properties with Lustrous tokens only.
4. **Sample-Sized Chrome Only:** Keep headers lightweight (title, framework badge, session status badge, Light/Dark/System theme toggle)—no multi-page routers, navigation sidebars, or app-shell ceremony.
5. **Public Registry Invariant:** Committed `package.json` files must resolve both `@ghchinoy/livebridge` and `@ghchinoy/lustrous-lit` from public `npmjs.com` so `make install && make verify` passes on a clean clone.

## §0 Coordinator Startup Checklist (`/swarm` + `bd`)

Before spawning any worker:
1. Run `swarm(action="models", all=true)` to verify exact model identifiers.
2. Verify canonical Dolt server is running (check stdout for `Dolt server: running`; `bd dolt status` always exits `0`).
3. Inspect `bd ready --json` (unsandboxed) and group leaf tasks into conflict-free waves with **strictly disjoint owned file paths**.
4. Write `<appData>/brain/<conversation-id>/.system_generated/swarm/plan.json` and update it as waves shift.
5. **Intentional Model Routing:** Pin core/leaf workers to **`gemini-helium`** (do **NOT** use `gemini-4-hydrogen`); use a stronger reasoning model for Coordinator, `verifier`, cross-module wiring, and complex UI tasks (`model:reasoning`).
6. Keep final-wave authors parked (`waiting`) until `verifier` signs off, then merge, close finished tasks/epic, run `bd export -o .beads/issues.jsonl`, post a single `[done] <summary>` (no `@mention`), and kill finished workers.

## Swarm + Beads (`bd`) Protocol

When executing epics via `/swarm` with `bd`, all agents follow these rules:

1. **Single Dolt Server Topology (Always Unsandboxed, `zsh`-Safe):**
   - `.beads/dolt/` and `.beads/dolt-server.port` are gitignored and live **only** in the canonical repo root (`/Users/ghchinoy/projects/livebridge-examples`).
   - Every agent MUST run `bd` **unsandboxed** (`BypassSandbox: true`) against the canonical root using a shell function (never `BD="..."`, which breaks word-splitting in `zsh`):
     ```bash
     export BEADS_ACTOR="swarm:<roster-name>"
     export BEADS_DOLT_AUTO_START=false
     export BEADS_DOLT_SERVER_PORT="$(cat /Users/ghchinoy/projects/livebridge-examples/.beads/dolt-server.port)"
     bd_repo() { bd -C /Users/ghchinoy/projects/livebridge-examples "$@"; }
     ```
   - Never run bare `bd` inside a `share`/`branch` worktree, never start a second `dolt sql-server`, and never run `bd` inside a sandbox (sandboxed `EPERM` probes delete `.beads/dolt-server.pid`/`.port` and lock out sibling workers).
2. **Task Lifecycle (Option A: Self-Closing Leaf Tasks + Verifier Gate):**
   - **Author workers (`workspace: "share"`):** Claim before coding (`bd_repo update <id> --claim`). File discovered bugs under `<epic-id>` with `--deps "discovered-from:<id>"`. When local gates pass, commit cleanly (excluding `.beads/`), comment branch/SHA/commands, close your leaf task (`bd_repo close <id> --reason "..."`), and `@coordinator [done]` (include exact exported signatures & JSON field names for Wave 1 handoffs).
   - **Prompt-timeout fallback:** If an unsandboxed `bd_repo` call times out waiting for approval, commit cleanly on your branch and post `@coordinator [done]` with the task ID and commit SHA so the Coordinator can close it under `BEADS_ACTOR="swarm:<roster-name>"`.
   - **Verifier (`workspace: "inherit"`, `BEADS_ACTOR="swarm:verifier"`):** Runs full repo gates (`make verify`) plus an explicit **Go API ↔ Frontend UI Contract Check** and **AGENTS.md / Lustrous CSP Review** on the merged canonical tree. Files blocking P1 bugs (`--parent <epic-id> --deps "blocks:<epic-id>" -t bug -p 1`) and `@mentions` the responsible parked author, or comments sign-off on `<epic-id>` and `@coordinator`.
   - **Coordinator (`workspace: "inherit"`):** Dispatches waves with strictly disjoint owned paths, merges branches, triggers `verifier`, and is the only agent that exports `.beads/` or closes parent epics.
3. **Single-Writer Rule for `.beads/` (Coordinator-Only Export & Sync):**
   - Workers MUST NOT modify, stage, or commit `.beads/` files, and MUST NOT run `bd sync` or `bd export`. Only the Coordinator exports `.beads/issues.jsonl` and syncs at wave/epic checkpoints.
4. **Dual-Channel Etiquette:**
   - Swarm board = real-time wakeup (`@coordinator`, `@verifier`, `@<worker>`); `bd` = durable ledger. Update both on every handoff.
5. **Project Quality Gates:**
   - Go authors (`samples/<name>`): `gofmt -s -l .`, `go vet .`, `golangci-lint run .`, `go test -race .`, `go build -o /dev/null .`.
   - Frontend authors (`samples/<name>/frontend`): `npm run typecheck` (`tsc --noEmit`), `npm run build` (`vite build`).
   - Verifier / Coordinator full gate (repo root): `make verify` (`lint` + `test` + `build-fe` + Go builds across all samples).

This project uses **bd** (beads) for issue tracking. Run `bd prime` for full workflow context.

> **Architecture in one line:** Issues live in a local Dolt database
> (`.beads/dolt/`); cross-machine sync uses `bd dolt push/pull` (a
> git-compatible protocol), stored under `refs/dolt/data` on your git
> remote — separate from `refs/heads/*` where your code lives.
> `.beads/issues.jsonl` is a passive export, not the wire protocol.
>
> See [sync-concepts](https://github.com/gastownhall/beads/blob/main/docs/core-concepts/sync-concepts.md)
> for the one-screen overview and anti-patterns (don't treat JSONL as the
> source of truth; don't `bd import` during normal operation; don't
> reach for third-party Dolt hosting before trying the default).

## Quick Reference

```bash
bd ready              # Find available work
bd show <id>          # View issue details
bd update <id> --claim  # Claim work atomically
bd close <id>         # Complete work
bd dolt push          # Push beads data to remote
```

## Non-Interactive Shell Commands

**ALWAYS use non-interactive flags** with file operations to avoid hanging on confirmation prompts.

Shell commands like `cp`, `mv`, and `rm` may be aliased to include `-i` (interactive) mode on some systems, causing the agent to hang indefinitely waiting for y/n input.

**Use these forms instead:**
```bash
# Force overwrite without prompting
cp -f source dest           # NOT: cp source dest
mv -f source dest           # NOT: mv source dest
rm -f file                  # NOT: rm file

# For recursive operations
rm -rf directory            # NOT: rm -r directory
cp -rf source dest          # NOT: cp -r source dest
```

**Other commands that may prompt:**
- `scp` - use `-o BatchMode=yes` for non-interactive
- `ssh` - use `-o BatchMode=yes` to fail instead of prompting
- `apt-get` - use `-y` flag
- `brew` - use `HOMEBREW_NO_AUTO_UPDATE=1` env var

<!-- BEGIN BEADS INTEGRATION v:1 profile:minimal hash:1105d646 -->
## Beads Issue Tracker

This project uses **bd (beads)** for issue tracking. Run `bd prime` to see full workflow context and commands.

### Quick Reference

```bash
bd ready              # Find available work
bd show <id>          # View issue details
bd update <id> --claim  # Claim work
bd close <id>         # Complete work
```

### Rules

- Use `bd` for ALL task tracking — do NOT use TodoWrite, TaskCreate, or markdown TODO lists
- Run `bd prime` for detailed command reference and session close protocol
- Use `bd remember` for persistent knowledge — do NOT use MEMORY.md files

**Architecture in one line:** issues live in a local Dolt DB; sync uses `refs/dolt/data` on your git remote; `.beads/issues.jsonl` is a passive export. See https://github.com/gastownhall/beads/blob/main/docs/core-concepts/sync-concepts.md for details and anti-patterns.

## Agent Context Profiles

The managed Beads block is task-tracking guidance, not permission to override repository, user, or orchestrator instructions.

- **Conservative (default)**: Use `bd` for task tracking. Do not run git commits, git pushes, or Dolt remote sync unless explicitly asked. At handoff, report changed files, validation, and suggested next commands.
- **Minimal**: Keep tool instruction files as pointers to `bd prime`; use the same conservative git policy unless active instructions say otherwise.
- **Team-maintainer**: Only when the repository explicitly opts in, agents may close beads, run quality gates, commit, and push as part of session close. A current "do not commit" or "do not push" instruction still wins.

## Session Completion

This protocol applies when ending a Beads implementation workflow. It is subordinate to explicit user, repository, and orchestrator instructions.

1. **File issues for remaining work** - Create beads for anything that needs follow-up
2. **Run quality gates** (if code changed) - Tests, linters, builds
3. **Update issue status** - Close finished work, update in-progress items
4. **Handle git/sync by active profile**:
   ```bash
   # Conservative/minimal/default: report status and proposed commands; wait for approval.
   git status

   # Team-maintainer opt-in only, unless current instructions forbid it:
   git pull --rebase
   git push
   git status
   ```
5. **Hand off** - Summarize changes, validation, issue status, and any blocked sync/commit/push step

**Critical rules:**
- Explicit user or orchestrator instructions override this Beads block.
- Do not commit or push without clear authority from the active profile or the current user request.
- If a required sync or push is blocked, stop and report the exact command and error.
<!-- END BEADS INTEGRATION -->

<!-- BEGIN BEADS CODEX SETUP: generated by bd setup codex -->
## Beads Issue Tracker

Use Beads (`bd`) for durable task tracking in repositories that include it. Use the `beads` skill at `.agents/skills/beads/SKILL.md` (project install) or `~/.agents/skills/beads/SKILL.md` (global install) for Beads workflow guidance, then use the `bd` CLI for issue operations.

### Quick Reference

```bash
bd ready                # Find available work
bd show <id>            # View issue details
bd update <id> --claim  # Claim work
bd close <id>           # Complete work
bd prime                # Refresh Beads context
```

### Rules

- Use `bd` for all task tracking; do not create markdown TODO lists.
- Run `bd prime` when Beads context is missing or stale. Codex 0.129.0+ can load Beads context automatically through native hooks; use `/hooks` to inspect or toggle them.
- Keep persistent project memory in Beads via `bd remember`; do not create ad hoc memory files.

**Architecture in one line:** issues live in a local Dolt DB; sync uses `refs/dolt/data` on your git remote; `.beads/issues.jsonl` is a passive export. See https://github.com/gastownhall/beads/blob/main/docs/core-concepts/sync-concepts.md for details and anti-patterns.
<!-- END BEADS CODEX SETUP -->


<!-- headroom:rtk-instructions -->
# RTK (Rust Token Killer) - Token-Optimized Commands

When running shell commands, **always prefix with `rtk`**. This reduces context
usage by 60-90% with zero behavior change. If rtk has no filter for a command,
it passes through unchanged — so it is always safe to use.

## Key Commands
```bash
# Git (59-80% savings)
rtk git status          rtk git diff            rtk git log

# Files & Search (60-75% savings)
rtk ls <path>           rtk read <file>         rtk grep <pattern>
rtk find <pattern>      rtk diff <file>

# Test (90-99% savings) — shows failures only
rtk pytest tests/       rtk cargo test          rtk test <cmd>

# Build & Lint (80-90% savings) — shows errors only
rtk tsc                 rtk lint                rtk cargo build
rtk prettier --check    rtk mypy                rtk ruff check

# Analysis (70-90% savings)
rtk err <cmd>           rtk log <file>          rtk json <file>
rtk summary <cmd>       rtk deps                rtk env

# GitHub (26-87% savings)
rtk gh pr view <n>      rtk gh run list         rtk gh issue list

# Infrastructure (85% savings)
rtk docker ps           rtk kubectl get         rtk docker logs <c>

# Package managers (70-90% savings)
rtk pip list            rtk pnpm install        rtk npm run <script>
```

## Rules
- In command chains, prefix each segment: `rtk git add . && rtk git commit -m "msg"`
- For debugging, use raw command without rtk prefix
- `rtk proxy <cmd>` runs command without filtering but tracks usage
<!-- /headroom:rtk-instructions -->
