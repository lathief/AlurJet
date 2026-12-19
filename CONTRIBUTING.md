# Contributing to AlurJet

Thank you for considering contributing to AlurJet. Before opening a pull request, read [ROADMAP.md](ROADMAP.md), [SYSTEM_DESIGN.md](SYSTEM_DESIGN.md), and [docs/getting-started/development.md](docs/getting-started/development.md).

## Scope and Design Discipline

- Keep changes focused: one PR per clear goal.
- Preserve layer boundaries: `internal/controllers` (Fiber only) -> `internal/usecases` -> `internal/domain` -> `internal/repositories/mysql` / `internal/connectors/http`.
- Do not add external dependencies without documenting the rationale in [docs/ai/decisions.md](docs/ai/decisions.md).
- Any change affecting HTTP contracts, error codes, or database schema must update [docs/openapi.yaml](docs/openapi.yaml), reference docs (`docs/reference/`), and migrations in the same PR.

## Local Development Workflow

1. Fork or create a branch from `master`.
2. Make changes with unit tests (table-driven, no real network I/O) and MySQL integration tests (`-tags=integration`) when modifying repository, worker, or transaction logic.
3. Run verification before opening a PR:

```bash
gofmt -l .
go vet ./...
golangci-lint run ./...
go test -race -count=1 ./...
make test-integration
make docs-check
```

## Coding & Commit Conventions

- Code, comments, error codes, and structured logs are in **English**; project guides and reference docs are in **Indonesian** (with bilingual `README.md` / `README.id.md`).
- Pass `context.Context` as the first parameter for all I/O functions.
- Wrap errors with `%w` and inspect via `errors.Is` / `errors.As`. Never `panic` in request or worker paths.
- Never log raw tokens, header values, payloads, or DSNs.
- Use Conventional Commits prefixes: `feat:`, `fix:`, `docs:`, `test:`, `chore:`.

## License

By contributing, you agree that your contributions will be licensed under the [Apache-2.0 License](LICENSE).
