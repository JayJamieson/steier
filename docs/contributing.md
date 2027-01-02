# Contributing

This page is for people changing steier itself. To extend steier without changing it, see [Write a provider](providers.md) and [Write a state store](stores.md).

## Build and test

steier needs Go 1.27. If `go version` shows an older Go, put Go 1.27 first on your `PATH`.

```sh
go build ./... && go vet ./...
go test -race -p 2 ./...
```

Keep the package parallelism at `-p 2`. CI runs the same two commands on every push and pull request.

To run the CLI from the checkout, pass a project directory. `plan` calls no provider for a program with no reads and no `adopt`, so this works without a Slicer daemon:

```sh
go run ./cmd/steier --dir examples/hello plan
```

## Build the docs

Zensical 0.1.9 builds the site from `docs/`, with the navigation in `mkdocs.yml`:

```sh
uvx zensical==0.1.9 build --strict
```

The build writes `site/`, which git ignores. `--strict` fails on a link to a page or heading that does not exist. `uvx zensical==0.1.9 serve` builds the site and serves it locally. The `docs` workflow builds the site on every pull request and publishes it to GitHub Pages from `main`.

Link to other pages with relative Markdown links, such as `[How steier works](how-it-works.md)`. `mkdocs.yml` leaves `docs/example-provider`, `docs/example-store` and Go files out of the site, so link to those on GitHub.

## Find your way around

| Path | What it holds |
| --- | --- |
| `cmd/steier` | The CLI's flags, output formatting and exit codes, and the end-to-end tests that build the binary. |
| `internal/engine` | Loads a program and runs one pass of it in a plan sandbox, with `prelude.js`, to find what it declares, where it cuts and what it reads. |
| `internal/apply` | Turns passes into plans, saved plans, the apply loop, destroy and refresh. |
| `internal/rewrite` | Rewrites each program file with acorn, inside an ajar sandbox, so the planner sees every decision. |
| `internal/provider` | The `Provider` interface between the engine and providers, the schema, secret handles and provider sources. |
| `internal/jsdriver` | Runs a provider folder's `driver.js` and a store folder's `store.js`, with `steier:http` and `steier:fs`. |
| `internal/state` | The project file, each stage's state, stores, locks and leases, local secrets and other stacks' records. |
| `internal/pin` | Fetches remote provider sources and pins them in `steier.lock`. |
| `internal/diag` | The error catalog: each code's meaning and fix. |
| `internal/fakeprovider` | An in-memory Go provider for the planner scenarios and the apply tests. |
| `internal/slicertest` | A fake Slicer daemon on a unix socket, for tests of the Slicer provider. |
| `internal/storetest` | A fake HTTP state server, for tests of JavaScript state stores. |
| `internal/pintest` | A fake of the GitHub API and an archive host, for tests of `steier lock`. |
| `internal/leakcheck` | Fails a test that leaves goroutines running. |
| `providers/slicer` | The Slicer provider, a `schema.json` and a `driver.js`. |
| `docs` | This site's pages. The Go package embeds `reference.md`, which `steier reference` prints. |
| `docs/example-provider/notes` | A complete small provider, which `TestExampleProvider` applies. |
| `docs/example-store/http` | A complete small state store, which `TestExampleStore` uses. |
| `examples` | Programs that use the Slicer provider: `hello`, `lab` and `decide`. |
| `testdata/scenarios` | Planner scenarios and their golden output. |

## Follow the ground rules

- Never block an ajar sandbox's owner goroutine. Every blocking operation is a promise that a separate goroutine settles through `Host.Go` or `Host.GoWait`. `host.Fn` does this for host module functions.
- Release everything on `Close`. Each plan pass and each provider call gets its own sandbox, closed before the call returns. No goroutine, lock or file handle may outlive it.
- Call `leakcheck.Check(t)` first in every test that starts a sandbox, before registering cleanups that close sandboxes, and do not run such tests in parallel.
- Resolve a secret's value only in Go, at the moment a provider uses it. It never enters a JavaScript VM, the state file or a journal. Pass anything a host module returns to JavaScript through `SecretResolver.Redact`.
- Reach providers from the engine only through `internal/provider.Provider`. `internal/jsdriver` is the one production implementation, and no provider is compiled into the binary.
- Keep a driver's ways out of its sandbox to `steier:http` and `steier:fs`. File paths they take stay inside the project, through `provider.Env.Local`, and everything they return passes through `SecretResolver.Redact`.
- Keep `cmd/steier` to flags, output formatting and exit codes. Behaviour lives in `internal/`.
- Test the Slicer provider against `internal/slicertest`. Never point a test at a real Slicer daemon.
- Use only the standard library, ajar and what ajar pulls in. Ask before adding another dependency.
- Make small commits, one concern each. Do not commit generated files or build output.

## Start each file with its license

Every Go, JavaScript and YAML file starts with an SPDX header in that file's comment syntax:

```go
// SPDX-License-Identifier: MIT
```

```yaml
# SPDX-License-Identifier: MIT
```

Markdown files have none. The planner scenarios in `testdata/scenarios/` have none either, because their output names lines and columns, and a header would shift every location in `golden.txt`.

## Regenerate checked files

Some files are checked by tests that can rewrite them. After an intended change, run the command, then read the diff before you commit it.

| File | Checked by | Rewrite it with |
| --- | --- | --- |
| `testdata/scenarios/golden.txt` | `TestScenarios` in `internal/engine` | `go test ./internal/engine -run TestScenarios -update` |
| the Errors section of [Program API](reference.md), `docs/reference.md` | a test in `internal/diag` | `go test ./internal/diag -update` |

`TestScenarios` plans each folder of `testdata/scenarios` against `internal/fakeprovider` and compares the plans with `golden.txt`. A scenario is a folder with a `steier.js` whose `// expect:` line says what it should plan, and it may hold a `state.json`, a `live.json` of things for `adopt` to find, and a `stacks.json` of other stacks' outputs.

`internal/diag/catalog.go` holds every error code with its meaning and fix. `TestEveryCodeHasAnEntry` fails when the source emits a code the catalog lacks, or the catalog holds a code nothing emits, so add a new code to the catalog and then rewrite the reference.

One test checks a page against code and has nothing to rewrite. `TestSlicerReference` in `docs/slicer_test.go` fails when [Slicer provider](slicer.md) and `providers/slicer/schema.json` disagree on a config key, prop, output, read argument or result field, its type or its flags, or when the page leaves out a code the catalog lists for the provider. Fix the page by hand.
