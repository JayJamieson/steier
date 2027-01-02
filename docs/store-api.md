# State store API

This page is the contract between steier and a state store folder. It covers how `steier.json` names the store, the two functions `store.js` exports, when steier calls them, and what steier keeps in the document they store. For the steps to build one, see [Write a state store](stores.md). For using one, see [Share state between machines](shared-state.md).

## The store folder

A store is a folder of the project with one file steier needs, `store.js`, an ES module. It may import other modules of its folder by a path starting with `./` or `../`, and nothing outside it. A folder without `store.js` fails every command that reads the state.

`steier.json` names the store in `state`, and every stage of the project uses it:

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

| Key | Meaning |
| --- | --- |
| `store` | The store folder's path from the project directory. It starts with `./` or `../`, or steier refuses `steier.json`. |
| `config` | Any JSON value. It reaches `store.js` as written, with secret handles in place. |

Without `state`, each stage keeps its state in `.steier/stages/<stage>/state.json`.

## store.js

```js
export async function read({ project, stage, config }) {
	return { data, version }
}
export async function write({ project, stage, config, data, version }) {
	return { version }
}
```

### Inputs

| Field | In | Value |
| --- | --- | --- |
| `project` | both | The `name` in `steier.json`. |
| `stage` | both | The stage, such as `dev`. |
| `config` | both | `state.config` from `steier.json`, with secret handles in place. |
| `data` | `write` | The stage's state document, a JSON text. |
| `version` | `write` | The version the store last returned for this document, or `null` when nothing may be stored yet. |

### Results

| Function | Returns |
| --- | --- |
| `read` | `{ data, version }`. `data` is the document as `write` stored it, a string, and `version` is a non-empty string naming that copy. When the stage has no document, `data` is `null`, and steier ignores `version`. |
| `write` | `{ version }`, the new copy's version, a non-empty string. |

A `read` that returns `data` without a `version`, and a `write` that returns no `version`, fail the command.

### The compare-and-swap rule

`write` stores `data` only if the stored copy's version still equals `version`, and a `version` of `null` means that no copy may exist yet. On a mismatch, `write` throws an `Error` whose `name` is `E_STATE_CONFLICT`, and stores nothing. steier treats that error as a conflict and any other thrown error as a failure of the command, with the error's message.

A version is the store's own name for one stored copy, such as an HTTP `ETag` or an object generation number. steier keeps it and passes it back unchanged.

## When steier calls the store

| Command or event | Calls |
| --- | --- |
| Every command that uses a stage's state, such as `plan`, `apply`, `status` or `refresh` | a `read` when it starts |
| `apply`, `destroy`, `refresh --write` and `stage rm` taking the stage lock | a `write` that adds a lease |
| each save during a run, after every operation | a `write` |
| a run holding the lock, a minute after its last write | a `write` that renews the lease |
| a run holding the lock, every 15 seconds between writes, and before each round and each deletion | a `read` |
| the end of a run | a `write` without the lease |
| `steier abort`, from any machine | a `read` and a `write` that sets `lease.abort` |
| `steier.outputs` of this stage in another project | a `read` |
| another project's `apply`, `destroy` or `stage rm` that reads this stage's outputs | a `read` and a `write` of `consumers` |

A conflict during a save makes steier read the document again and compare it with its last write. When only `lease.abort` or `consumers` changed, steier takes them and writes again, up to five writes in one save. When another run holds the lease, the run fails with `E_LOCK_LOST`. Any other change fails the run with `E_STATE_CONFLICT`. [How steier works](how-it-works.md) explains the lease and this rule.

One run makes its writes one at a time. Several runs, on one machine or many, may call the store at once.

## The state document

`data` is a JSON object. A store keeps it as an opaque string and returns it byte for byte. steier reads and writes these fields:

| Field | Holds |
| --- | --- |
| `version` | The document's format, `2` at this release. A steier that reads a higher one refuses it. |
| `lastGen` | The last generation steier gave a resource. |
| `rows` | One row per resource, by key: its type, provider, config, props, outputs, physical ID, dependencies, generation and options. |
| `providers` | Where each provider was loaded from, with its pin. |
| `outputs` | The program's exports as of its last converged apply. |
| `reads` | The other stacks this stage reads. |
| `consumers` | The other stacks that read this stage. |
| `lease` | The stage lock while a run holds it: `holder`, `pid`, `host`, `acquired`, `expires` and `abort`. |

Props and config keep secret handles, never values. The document holds no secret's value, but it does hold outputs, such as IP addresses, and PBKDF2 pins of the secrets that props take.

## The sandbox

Each call runs in a new ajar sandbox that steier closes before the call returns, with the same globals and modules as a driver, which [Provider API](provider-api.md#the-sandbox) lists. The differences are these:

- `steier:http` resolves the handles in `config` with the secrets of the stage it serves. For another project's stage, those are that project's secrets on this machine.
- `console` output goes to steier's standard error as log lines, as a driver's does, tagged with `store=<folder>`.
- Each call may run for 20 minutes.

With `STEIER_JOURNAL_DIR` set, each call writes a journal named `<folder>-<function>-<random>.jsonl`, such as `http-write-1234.jsonl`.
