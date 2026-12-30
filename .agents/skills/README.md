# Workspace Agent Skills

Repo-native, Go-tuned cleanup workflows for `s3stat`. Shared project invariants live in [`AGENTS.md`](../../AGENTS.md).

## Skills

| Skill | Purpose |
|---|---|
| [`slop-clean`](./slop-clean/SKILL.md) | Bounded pass (supports read-only `--review`) for duplicate types/logic, 1-line stdlib wrappers, shared domain rules, and missing offline unit tests. |
| [`code-cleanup`](./code-cleanup/SKILL.md) | Diff-based pass against `main` to remove narrating comments, commented-out code, and redundant boilerplate, converting comment-delimited test scenarios into `t.Run` subtests. |
| [`deslop`](./deslop/SKILL.md) | Structural pass for splitting oversized Go files (>350–400 lines) within existing `internal/*` packages and extracting shared helpers across sibling adapters. |

## Recommended order

Run cleanup passes in sequence when polishing a PR or auditing the repo:

1. `slop-clean --review` (then apply agreed fixes)
2. `code-cleanup`
3. `deslop`

## Discovery

- Agents that follow the `.agents/skills/*/SKILL.md` convention (Antigravity, Codex, Copilot, Cursor) discover these automatically from the repo root.
- Claude Code reads `.claude/skills/` by default; Claude Code users can reference these `SKILL.md` files directly or copy/symlink them locally.
