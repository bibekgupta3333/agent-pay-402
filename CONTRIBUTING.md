# Contributing

- Branch from `main`: `feat/<topic>`, `fix/<topic>`, `docs/<topic>`. Open a PR; merge when CI is green.
- Commit style: Conventional Commits (`feat:`, `fix:`, `docs:`, `test:`, `chore:`). No WBS IDs in commit messages or PR titles.
- Split large changes into small logical commits that each build and pass tests (`git rebase --exec 'make all'`).
  Merge by fast-forwarding `main` from the command line; don't use GitHub's squash or rebase buttons.
- Commits are authored and committed by `bibekgupta3333 <bibekgupta3333@gmail.com>` only; no co-author trailers (D-40).
- Binding decisions live in `docs/design-decisions.md` (`D-xx`). Don't contradict them silently.
- Follow `docs/coding-standards.md` (stdlib first, 70 % OOP / 30 % functional, money as int64 atomic units).
- Add a `CHANGELOG.md` entry under `[Unreleased]`; record non-obvious reasoning in `memory.md`; tick `WBS.md`.
- Run `make all` before pushing.
