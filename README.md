# steier

steier is infrastructure as code in plain JavaScript. A project's `steier.js` says what should exist, `steier plan` shows what would change, and `steier apply` makes it so. It runs the program on [ajar](https://github.com/JayJamieson/ajar), a sandboxed JavaScript runtime in pure Go, so steier is a single binary with no Node and no cgo.

```js
const slicer = steier.provider("./providers/slicer", {
  url: "/var/run/slicer/slicer.sock",
  token: steier.secret("slicer_token"),
})

const web = slicer.vm.VM("web", { cpus: 1, ramGb: 2 })
slicer.vm.File("env", { vm: web.hostname, path: "/etc/web.env", content: `IP=${web.ip}\n` })

export const ip = web.ip
```

`web.ip` does not exist until the VM does. steier plans around that: the file waits for the VM, and `apply` runs the program again, round by round, until everything it declares exists. Decisions on values that are not known yet are previewed both ways in `plan`. Secrets stay handles in JavaScript and reach the provider's request only in Go.

Providers are folders loaded at runtime, a `schema.json` and a `driver.js`. SlicerVM microVMs are the first.

## Quick start with Slicer

Build steier from a clone (Go 1.27):

```sh
go build -o ~/.local/bin/steier ./cmd/steier
```

Make a project and give it the Slicer provider:

```sh
mkdir web && cd web
steier init
cp -r /path/to/steier/providers/slicer providers/slicer
steier secret set slicer_token < ~/.slicer/token
```

Write `steier.js` as above, with `url` set to your daemon's socket (or its http(s) URL) and `group` set when the daemon has more than one host group. Then:

```sh
steier plan
steier apply
steier refresh --check
steier destroy
```

`examples/` has three programs: `hello` (one VM and a file), `lab` (two VMs, nginx, a probe and a secret) and `decide` (branching on values known only after apply). They name the provider as `../../providers/slicer` and a daemon socket you will want to change.

## Commands

| Command | What it does |
| --- | --- |
| `steier init` | Makes the directory a project: `steier.json`, `steier.js`, `.gitignore`, and the stage `dev`. |
| `steier reference` | Prints what a program can say. |
| `steier stage new <name>`, `ls`, `rm <name> [--force]` | Manages stages. Each has its own state and secrets. |
| `steier plan [--out <file>]` | Shows what apply would do, and saves the plan. |
| `steier apply [--plan <file>] [--yes]` | Makes what the program declares exist. At a terminal it shows the plan and asks first. |
| `steier destroy [--yes]` | Deletes everything the stage's state holds. |
| `steier refresh [--check] [--write]` | Compares the state with what is live. `--check` exits 0 when clean, 1 when a check failed and 2 on drift. `--write` records what it found. |
| `steier status` | Summarizes the state and says what to do next. |
| `steier schema [<provider or type>]` | Lists the program's providers and types, or prints one schema. |
| `steier secret set <name>` | Stores a secret for the stage, read from stdin. |
| `steier abort` | Asks the run holding the stage lock to stop. |

Every command takes `--dir <project>` and `--json`. Those that use a stage take `--stage <name>` (default `dev`). Exit codes are 0 done, 1 failed, 2 a usage error or drift found by `refresh --check`, and 3 when `apply --plan` stopped past what the plan approved.

State, secrets and locks live under `.steier/` in the project. A secret is read from `STEIER_SECRET_<NAME>` when set, and otherwise from the stage's store.

## Providers

| Provider | Folder | Types |
| --- | --- | --- |
| Slicer | `providers/slicer` | `vm.VM`, `vm.File`, `vm.Exec`, `vm.Download`, and the read `groups.getGroup` |

A provider is a folder in the project, named by a literal path: `steier.provider("./providers/slicer", config)`. steier does not fetch providers from URLs and keeps no lock file yet. Copy the folder into the project, and keep it in version control with the program.

A driver is plain JavaScript that reaches the world through two modules steier supplies: `steier:http`, which sends requests over TCP or a unix socket and resolves secrets in Go at send time, and `steier:fs`, which hashes and stats project files. `docs/providers.md` is the contract, with a worked example in `docs/example-provider/notes`.

## Not yet

- Remote state. State is a file in `.steier/`, locked per stage with `flock`, so one machine at a time.
- Renaming a resource without replacing it.
- Fetching providers from URLs, a lock file, and `plugin new`, `plugin test` or `plugin fake` commands.
- `steier update` or any self-update.
- TypeScript entry files. `steier.js` and its imports are JavaScript.
- Windows. Stage locks need `flock`.

## More

- `docs/reference.md`: what a program can say, the rules the planner enforces, and the Slicer types. `steier reference` prints it.
- `docs/how-it-works.md`: passes, cuts, the apply loop, saved plans, drift and secrets.
- `docs/providers.md`: writing a provider.

API design inspired by Thermite.

## License

MIT. See `LICENSE` and, for the bundled acorn parser, `THIRD_PARTY.md`.
