# steier

steier is an infrastructure-as-code tool. A project's `steier.js` says what should exist, and `steier apply` makes it so. It runs the program on ajar (`github.com/JayJamieson/ajar`), which runs JavaScript on Ekuma, a pure-Go engine. Providers are folders (`schema.json` plus `driver.js`) that a program names by path and steier loads at runtime. SlicerVM, in `providers/slicer`, is the first.

Read `docs/how-it-works.md` for the passes, the apply loop and where secrets go. `docs/providers.md` is the provider folder contract and the `steier:http` and `steier:fs` APIs.

## Commands

steier needs Go 1.27. If `go version` shows an older Go, put 1.27 first on `PATH`. On the owner's machine that is `export PATH=$HOME/.local/go/bin:$PATH`.

- Build and vet: `go build ./... && go vet ./...`
- Test: `go test -race -p 2 ./...`. Keep parallelism at `-p 2`.
- Run the CLI: `go run ./cmd/steier --dir <project> <command>`. Tests run the Slicer provider against `internal/slicertest`, a fake daemon on a unix socket. Never point a test at a real Slicer daemon.
- Build the docs site: `uvx zensical==0.1.9 build --strict`, which writes `site/`. `mkdocs.yml` is the navigation, and every page lives in `docs/`. `.github/workflows/docs.yml` publishes it to GitHub Pages from `main`.
- Regenerate the scenario golden file after an intended planner change: `go test ./internal/engine -run TestScenarios -update`, then read the diff.

## Ground rules

- Never block an ajar sandbox's owner goroutine. Every blocking operation is a promise that a separate goroutine settles through `Host.Go` or `Host.GoWait`. `host.Fn` already does this for host module functions.
- Release everything on `Close`. Each plan pass and each provider call gets its own sandbox, closed before the call returns. No goroutine, lock or file handle may outlive it.
- Every test that starts a sandbox calls `leakcheck.Check(t)` first, before registering cleanups that close sandboxes. Such tests must not run in parallel.
- A secret's value is resolved only in Go, at the moment a provider uses it, and never enters a JavaScript VM, the state file or a journal. Anything a host module returns to JavaScript goes through `SecretResolver.Redact`.
- The engine reaches providers only through `internal/provider.Provider`. `internal/jsdriver` is the one production implementation, and no provider is compiled into the binary. `internal/fakeprovider` is for tests.
- A driver's only ways out of its sandbox are `steier:http` and `steier:fs`. File paths they take must stay inside the project (`provider.Env.Local`), and everything they return passes through `SecretResolver.Redact`.
- `cmd/steier` is a thin shell: flags, output formatting and exit codes. Behaviour lives in `internal/`.
- Every Go, JavaScript and YAML file starts with an SPDX header, `SPDX-License-Identifier: MIT` in that file's comment syntax. Markdown files have none. The planner scenarios in `testdata/scenarios/` are the one exception: their output names lines and columns, so a header would shift every location in `golden.txt`.
- Dependencies are the standard library, ajar and what it pulls in. Ask before adding any other.
- Prefer small commits, one concern each. Do not commit generated files or build output.
