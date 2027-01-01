# steier reference

A project is a directory with `steier.json` and an entry module, `steier.js`. The program is ordinary JavaScript (ES modules, imports of other `.js` files in the project). It declares what should exist. `steier apply` makes it so.

## The steier global

| Name | What it does |
| --- | --- |
| `steier.provider(name, config)` | A provider, such as `steier.provider("slicer", { group: "vm" })`. Its types and reads hang off it: `slicer.vm.VM(...)`, `slicer.groups.getGroup(...)`. `config` is passed to every call. |
| `steier.secret(name)` | A handle to a secret, never its value. Only props marked `secretOk` or `secret` take it, alone or inside a template string. The value comes from `STEIER_SECRET_<NAME>` or from `steier secret set <name>`. |
| `steier.asset(path)` | A file in the project, as `{ path, hash }`. Pass it to a prop that copies files, such as `source` of `slicer.vm.File`. Editing the file changes the hash, so the resource updates. |
| `steier.component(id, fn)` | Runs `fn` with `id/` prefixed to every resource ID declared inside it, and returns what `fn` returns. |
| `steier.stage` | The stage name, such as `"dev"`. Plain data, safe to branch on. |

## Resources

```js
const web = slicer.vm.VM("web", { cpus: 1, ramGb: 2 })
const page = slicer.vm.File("page", { vm: web.hostname, path: "/srv/index.html", content: "hi" }, { dependsOn: [other] })
```

- The first argument is the ID. It must be a literal string, not built from a resource output (`E_ID_DERIVED`). A resource's key is `<type>:<component prefix><id>`, such as `slicer.vm.VM:web`, and must be unique (`E_DUPLICATE_KEY`).
- Props must exist in the type's schema (`E_UNKNOWN_PROP`). `steier schema <type>` prints them.
- The third argument is options. `dependsOn` lists resources that must be applied first even though no prop uses them.
- The call returns the resource's outputs. Reading an output the type lacks is `E_NO_SUCH_ATTR`.

## Known and pending values

An output is **known** when the state has it and the resource is unchanged, and **pending** when it will exist only after apply. Pending values flow into props, template strings and `JSON.stringify` as placeholders, and apply fills them in round by round.

Anything else on a pending value ends the current pass at that line, a **cut**:

- A decision (`if`, `? :`, `&&`, `||`, `===`, `<`, and so on) is a **boolean cut**. `plan` previews both answers.
- Any other use (`.slice()`, arithmetic, a loop, a spread, `Array.includes`) is a **plain cut**. `plan` shows what comes before it. The rest is planned once apply has produced the value.
- `x === null` and `typeof x` on an output are answered from its schema type without a cut.

A `try`/`catch` cannot swallow a cut.

## Reads

A read, such as `slicer.groups.getGroup({ name: "vm" })`, asks the provider about something steier does not manage. Its result is a plain, known value. A failed read stops the plan with `E_READ` or the provider's code.

## Outputs

Every `export` of `steier.js` is an output of the stack. `plan` and `apply` print them.

## Rules the planner enforces

| Code | Meaning |
| --- | --- |
| `E_UNKNOWN_PROVIDER` | `steier.provider(name)` names no provider in this binary. `steier schema` lists them. |
| `E_UNKNOWN_TYPE` | The provider has no such type or read. |
| `E_UNKNOWN_PROP` | The type has no such prop. |
| `E_NO_SUCH_ATTR` | The type has no such output. |
| `E_ID_DERIVED` | A resource ID is built from a resource output. |
| `E_DUPLICATE_KEY` | Two resources share a key. |
| `E_SECRET_LEAK` | A secret handle reached a prop that is not `secretOk`. |
| `E_SECRET_LITERAL` | A `secret` prop got a literal instead of a handle. |
| `E_SECRET_OP` | A secret handle was used in an operation other than joining text. |
| `E_SECRET_BRANCH` | The program branched on a secret handle. |
| `E_NONDETERMINISTIC` | The program read the clock or `Math.random`. A fixed `new Date(...)` is fine. |
| `E_ASSET_MISSING` | `steier.asset` names a file that does not exist in the project. |
| `E_PROGRAM` | The program wrote to a resource's outputs. |
| `E_PLAN_STALE` | `apply --plan`: the program, a provider or the state changed since the plan. |

## Slicer

| Type | Props | Outputs |
| --- | --- | --- |
| `slicer.vm.VM` | `group`, `cpus`, `ramGb`, `tags`, `userdata` (all replace the VM) | `hostname`, `ip`, `group` |
| `slicer.vm.File` | `vm`, `path` (replace), `content` (secretOk) or `source` (an asset), `mode`, `uid` | `path`, `sha256` |
| `slicer.vm.Exec` | `vm`, `run` (secretOk), `env` (secretOk), `uid`, `cwd`, `triggers`, `allowFailure`, `destroy` | `exitCode`, `stdout` |
| `slicer.vm.Download` | `vm`, `path`, `dest` (inside the project), `triggers` | `dest`, `sha256`, `bytes` |

Read: `slicer.groups.getGroup({ name })` returns `{ name, cpus, ramGb, count }`. An Exec runs again when its props change, so put what should re-run it in `triggers`. Output from an Exec has every secret value replaced with `***`.

The backend comes from the environment: `SLICER_URL` with `SLICER_TOKEN` or `SLICER_TOKEN_FILE` for the Slicer daemon, or `SLICER_URL=fake` for an in-process fake kept in `.steier/slicer-fake.json`.

## Commands

`steier --help` lists them. Each takes `--dir <project>` and `--json`, and the stage-scoped ones take `--stage <name>` (default `dev`).
