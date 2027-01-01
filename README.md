# steier

steier is infrastructure as code written in plain JavaScript. A project's `steier.js` declares what should exist. `steier plan` shows what would change, and `steier apply` makes it so. Programs run on ajar, a sandboxed JavaScript runtime written in pure Go, so steier is a single binary that needs neither Node nor cgo.

```js
const slicer = steier.provider("./providers/slicer", {
  url: "/var/run/slicer/slicer.sock",
  token: steier.secret("slicer_token"),
})

const web = slicer.vm.VM("web", { cpus: 1, ramGb: 2 })
slicer.vm.File("env", { vm: web.hostname, path: "/etc/web.env", content: `IP=${web.ip}\n` })

export const ip = web.ip
```

`web.ip` is unknown until the VM exists. So the file waits for the VM, and `apply` reruns the program until everything it declares exists. Secrets stay as handles in JavaScript, and Go fills in their values only when it sends a request.

## Install

```sh
go install github.com/JayJamieson/steier/cmd/steier@latest
```

This needs Go 1.27.

## Quick start

```sh
mkdir web && cd web
steier init
cp -r /path/to/steier/providers/slicer providers/slicer
steier secret set slicer_token < ~/.slicer/token
```

Write `steier.js` as above, setting `url` to your Slicer daemon's socket or URL. Then run:

```sh
steier plan
steier apply
steier destroy
```

`examples/` has three programs. `hello` creates one VM and a file. `lab` creates two VMs, nginx, a probe between them and a secret. `decide` branches on values that are only known after apply.

## Commands

```
init                          make the directory a project, with the stage dev
reference                     print what a program can say
stage new|ls|rm <name>        manage stages; each has its own state and secrets
plan [--out <file>]           show what apply would do
apply [--plan <file>] [--yes] apply the program, asking first at a terminal
destroy [--yes]               delete everything in the stage's state
refresh [--check] [--write]   compare state with what is live
status                        summarize state and what to do next
schema [<name>]               list providers and types, or print one schema
secret set <name>             store a secret for the stage, read from stdin
abort                         ask the run holding the stage lock to stop
```

Every command takes `--dir` and `--json`. Commands that use a stage take `--stage`, which defaults to `dev`. steier keeps state, secrets and locks under `.steier/`, or state in the store `steier.json` names. A secret set in `STEIER_SECRET_<NAME>` takes precedence over the stored one.

## Providers

A provider is a folder with a `schema.json` and a `driver.js`. A program names it by path, and steier loads it at runtime. Drivers reach the outside world only through two modules steier supplies. `steier:http` sends requests over TCP or a unix socket. `steier:fs` hashes and stats project files.

Slicer, in `providers/slicer`, is the first provider. See `docs/providers.md` to write another.

## Limitations

- State is local to one machine unless `steier.json` names a state store. Locks and secrets are always local, so two machines can still run apply on one stage at once. A store's compare-and-swap stops whichever saves second.
- Providers must be copied into the project. steier does not fetch them, and there is no lock file to pin them.
- Entry files are JavaScript, not TypeScript.
- Stage locks need a Unix system.

## Documentation

- `docs/reference.md` covers what a program can say. `steier reference` prints it.
- `docs/how-it-works.md` covers how plan and apply work.
- `docs/providers.md` covers writing a provider.
- `docs/stores.md` covers keeping state somewhere other than `.steier/`.

The API design is inspired by Thermite.

## License

MIT. The bundled acorn parser is also MIT; see `THIRD_PARTY.md`.
