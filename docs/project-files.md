# Project files

A project is a directory with a `steier.json`. This page describes each file steier reads or writes in it, and the files it keeps outside it.

```text
web/
  steier.json        the project: name, stages, state store     committed
  steier.js          the program                                committed
  steier.lock        pins of remote provider sources            committed
  providers/         provider folders the program names by path committed
  .gitignore         written by steier init                     committed
  .steier/           local state, secrets and locks             ignored
  out/               files that downloads write, by convention  ignored
```

Only `steier.json` is required. `steier.js` is required by every command that runs the program.

## steier.json

The project file. `steier init` writes it, and `steier stage new` and `steier stage rm` change it.

```json
{
  "name": "web",
  "stages": ["dev", "prod"],
  "state": {
    "store": "./stores/http",
    "config": { "url": "https://state.example", "token": { "$secret": "secret:state_token" } }
  }
}
```

| Field | Required | Meaning |
| --- | --- | --- |
| `name` | yes | The project's name. `steier init` sets it to the directory's name. steier uses it in the tag `steier=<name>/<stage>/<key>` that finds a lost VM, in the salt of each secret's hash, and where another stack names this one. |
| `stages` | yes | Every stage. A stage name is lowercase letters, digits and dashes, starts with a letter or a digit, and is at most 63 characters. |
| `state` | no | The state store that keeps every stage's state. Without it, each stage keeps its state in `.steier/stages/<stage>/state.json`. |
| `state.store` | with `state` | The store folder's path from the project, starting with `./` or `../`. |
| `state.config` | no | Any JSON value, passed to the store as it is. Write a secret as a handle, `{ "$secret": "secret:<name>" }`, and set its value with `steier secret set`. |

The [state store API](store-api.md) is the contract for a store folder, and [Share state between machines](shared-state.md) shows how to use one.

## steier.js

The program, an ES module. It may import other `.js` files of the project by a path that starts with `./` or `../`. It declares what should exist through the `steier` global, and its named exports are the stack's outputs. [The reference](reference.md) lists what it can say. `steier init` writes one that declares nothing and exports `stage`.

## steier.lock

The pins of the program's remote provider sources. `steier lock` writes it, and every other command reads it. Commit it.

```json
{
  "version": 1,
  "providers": {
    "github.com/acme/providers/slicer@main": {
      "name": "slicer",
      "commit": "b89376cd53dabe549be74ca66430da13a132bee7",
      "sha256": "62aeef6af6bd82c03367b5a4c1527aef75520bf1bd4a5658bb16ca4fffbf9c90"
    }
  }
}
```

| Field | Meaning |
| --- | --- |
| `version` | `1`. steier reads no other version. |
| `providers` | One entry for each remote source, keyed by the source as the program writes it. |
| `providers.<source>.name` | The provider's name, from its `schema.json`. |
| `providers.<source>.commit` | The commit of a GitHub source. An archive URL has none. |
| `providers.<source>.sha256` | The SHA-256 digest of the provider folder's files: each file's path, size and bytes, and each symlink's path and target. |

A folder of the project has no entry. A project with no remote source needs no `steier.lock`. See [Remote providers and steier.lock](remote-providers.md).

## .gitignore

`steier init` adds `.steier/` and `out/` to it, and keeps the lines already there.

## .steier/

Local files, one directory for each stage. Never commit it.

```text
.steier/
  stages/
    <stage>/
      state.json        the stage's state, without a state store
      state.json.lock   held while a run writes state.json
      secrets.json      the stage's secrets, mode 0600
      lock              the stage lock, without a state store
      abort             present while steier abort asks the run to stop
```

| File | Meaning |
| --- | --- |
| `state.json` | What steier made in the stage. Written after every change an apply makes. With a state store, the store holds this document instead. |
| `state.json.lock` | An empty file that a run locks while it compares and replaces `state.json`, because another stack's apply may write to it at the same time. |
| `secrets.json` | A JSON object of secret names to values, written by `steier secret set`. It stays local even with a state store. |
| `lock` | The stage lock of local state. A run that changes the stage locks it with `flock`, and writes its holder into it: `{ "holder", "pid", "host", "acquired" }`. The system releases the lock when the process ends. With a state store, the lock is a lease in the stored document instead. |
| `abort` | Written by `steier abort`. The run that holds the lock checks for it before each round of changes, before each deletion, and between the tries of a retry. Changes already running in a round finish. steier removes it when that run releases the lock, and when the next run takes the lock. |

`steier stage rm` deletes the stage's directory.

### state.json

A JSON document that steier writes. Edit it only through steier commands.

| Field | Meaning |
| --- | --- |
| `version` | The format's version, `2`. A newer steier may write a higher one, which this steier refuses to read. |
| `lastGen` | The last generation number given to a resource. |
| `rows` | One row per resource, keyed by its key, such as `slicer.vm.VM:web`. |
| `providers` | Where each provider came from: `{ "dir" }` for a folder of the project, or `{ "source", "commit", "sha256" }` for a remote source. `destroy` and `refresh` load a provider from here. |
| `outputs` | The program's outputs at the last converged apply. `destroy` clears it. |
| `reads` | The other stacks this stage reads: `[ { path, stage, project, outputs } ]`. |
| `consumers` | The stacks that read this one, keyed by their directory from this one and their stage: `{ "../app@dev": { project, outputs } }`. |
| `lease` | With a state store, the stage lock: `{ holder, pid, host, acquired, expires, abort }`. |

Each row has these fields:

| Field | Meaning |
| --- | --- |
| `type`, `provider` | The resource's type, such as `slicer.vm.VM`, and its provider's name. |
| `config` | The provider config it was applied with. A secret stays a handle, `{ "$secret": "secret:<name>" }`. |
| `props`, `outputs` | The props it was applied with, and what the provider returned. |
| `deps` | The keys of the resources it depends on. |
| `physical` | The provider's ID for it, such as a VM's hostname. |
| `gen`, `depGens` | Its generation, and each dependency's generation when it was applied. [How steier works](how-it-works.md#generations-a-recreated-thing-reaches-what-depends-on-it) explains them. |
| `secrets` | For each secret its props take, a salted PBKDF2-SHA256 hash of the value, never the value. |
| `drifted` | Set by `steier refresh --write` when the resource drifted. The next apply updates it. |
| `protect`, `retain`, `timeouts`, `attempts` | The resource options it was applied with. |

## Saved plans

`steier plan --out <file>` writes a JSON file that `steier apply --plan <file>` reads. Put it anywhere.

| Field | Meaning |
| --- | --- |
| `version` | The format's version, `1`. |
| `stage` | The stage it was planned for. `apply --plan` in another stage fails with `E_PLAN_STALE`. |
| `fingerprint` | A SHA-256 of the program, the providers, the stage, its state and the outputs of other stacks that the plan used. |
| `pins` | A hash of each other stack's output that the plan used. |
| `secrets` | A salted hash of each secret the plan's props take. |
| `branches` | The changes the plan approves, as `{ key: action }`, one object for each path through its previews. |
| `complete` | Whether the plan reached the end of the program. |

A saved plan holds no secret values, but its secret hashes let someone who has it test guesses at a secret. Keep it where you keep the state.

## out/

No command writes to `out/` on its own. It is where `slicer.vm.Download` writes in the examples, such as `dest: "out/probe.html"`, and `steier init` ignores it in git. A download's `dest` can be any path inside the project.

## Outside the project

| Path | Meaning |
| --- | --- |
| `$STEIER_CACHE_DIR/providers/<digest>/` | Fetched remote provider folders, shared by every project on the machine. Without `STEIER_CACHE_DIR`, the cache is `steier` in the user cache directory, such as `~/.cache/steier`. |
| `$STEIER_JOURNAL_DIR/*.jsonl` | One journal per provider or store call, when the variable is set. |

[CLI](cli.md#environment-variables) lists the environment variables.
