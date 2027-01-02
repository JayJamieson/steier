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
go install github.com/JayJamieson/steier/cmd/steier@main
```

This needs Go 1.27.

## Quick start

```sh
mkdir web && cd web
steier init
cp -r /path/to/steier/providers/slicer providers/slicer
steier secret set slicer_token < ~/.slicer/token
```

Write `steier.js` as above, setting `url` to your Slicer daemon's socket or URL. To fetch the provider instead of copying it, name it `"github.com/JayJamieson/steier/providers/slicer@main"` and run `steier lock`, which pins it in `steier.lock`. Then run:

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
lock [--update]               pin every remote provider source in steier.lock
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

Every command takes `--dir` and `--json`. Commands that use a stage take `--stage`, which defaults to `dev`. steier keeps state, secrets and locks under `.steier/`, or state and the stage lock in the store `steier.json` names. A secret set in `STEIER_SECRET_<NAME>` takes precedence over the stored one.

## Providers

A provider is a folder with a `schema.json` and a `driver.js`. A program names it by a path in the project, a folder of a GitHub repository at a ref, or the URL of an archive, and steier loads it at runtime. `steier lock` pins each remote source in `steier.lock` by its commit and a digest of its files, and every other command loads it by that pin. Drivers reach the outside world only through two modules steier supplies. `steier:http` sends requests over TCP or a unix socket. `steier:fs` hashes and stats project files.

Slicer, in `providers/slicer`, is the first provider. See [Writing a provider](docs/providers.md) to write another.

## Limitations

- State is local to one machine unless `steier.json` names a state store. With a store, the stage lock is a lease in the state document, so a run on one machine locks out the others, and `steier abort` reaches it from anywhere. The lease expires by the clocks of the machines that share it, so keep those clocks in sync ([Share state between machines](docs/shared-state.md#keep-clocks-in-sync)). Secrets are always local.
- A remote provider comes from GitHub or an https archive. There is no registry, and steier uses no git.
- Entry files are JavaScript, not TypeScript.
- The local state file, and its stage lock, need a Unix system. A state store does not.

## Documentation

The documentation site is https://jayjamieson.github.io/steier/. Its pages are the Markdown files in `docs/`.

- [The reference](docs/reference.md) covers what a program can say. `steier reference` prints it.
- [How steier works](docs/how-it-works.md) covers how plan and apply work.
- [Write a provider](docs/providers.md) and the [provider API](docs/provider-api.md) cover writing a provider.
- [Write a state store](docs/stores.md) and the [state store API](docs/store-api.md) cover keeping state somewhere other than `.steier/`.
- [Limitations](docs/limitations.md) lists what steier cannot do yet.

The API design is inspired by Thermite.

## License

MIT. The bundled acorn parser is also MIT; see `THIRD_PARTY.md`.
