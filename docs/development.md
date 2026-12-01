# Development

## Layout

A turbo monorepo. The package is `apps/calliope/` (`src/`, `__tests__/`, `scripts/`); the root `package.json` only delegates to `turbo run <task>`. Other top-level paths: `deploy/ouranos/` (the provider contract), `specs/` (spec-kit feature specs), `rules/sast/` (the opengrep ruleset), `openapi.json`, `docs/`.

Read [`CLAUDE-INIT.md`](https://git.notusmi.com/rob/calliope/src/branch/main/CLAUDE-INIT.md) for the repo map sessions load. Some of its transport and heartbeat notes lag the code; where they disagree with these pages, trust the code.

## Run the gate locally

```sh
bun install --frozen-lockfile
bun run format:check
bun run lint        # eslint, strict type-checked
bun run typecheck   # tsc --noEmit
bun run test        # vitest, no live network or database
bun run build
bun run gate        # all of the above
just sast           # opengrep taint rules
just vuln           # bun audit at high severity
```

Run from `apps/calliope/` for `bun run start:http` (the REST door; needs `STELLAR_REST_PLAINTEXT_PORT`), `bun run test:watch` and `bun run dev`. For a safe local run set `CALLIOPE_MCP_BACKEND=fixture`, which is in-memory.

Docs: `uvx --with mkdocs-techdocs-core mkdocs build --strict`.

## Tests

vitest, one spec file per module under `apps/calliope/__tests__/`; they use the fixture clients and stores. Keep vitest at `^5`: Stryker's vitest runner builds name patterns that vitest 3 cannot match, which runs zero tests per mutant and still prints a score. `stryker.config.json` sets `thresholds.break: 10` so that failure exits nonzero.

## How a change lands

1. Work in a worktree on a branch named for the board item.
2. Commit with the changelog grammar (`feat:`, `fix:`, `docs:` and so on); a code change bumps the version literal in `package.json`.
3. Open the pull with `git_pr`. The door runs the gate lane, then lands the pull with a two-parent merge once CI is green. Squash merges are not allowed.
4. The build lane builds the image on the push to `main`; flux rolls it.

Governance and rules live in Calliope and foundry-stocks, not here.
