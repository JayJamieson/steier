# Writing a state store

By default each stage keeps its state in `.steier/stages/<stage>/state.json`, on one machine. A state store keeps it somewhere else, such as an HTTP service that several checkouts share.

A store is a folder with one file:

```text
stores/http/
  store.js   an ES module that reads and writes one stage's state
```

`steier.json` names it, and the choice applies to every stage:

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

`store` is a path relative to the project and starts with `./` or `../`. `config` is any JSON value and reaches the store as it is. `steier.json` is committed, so put a secret in `config` as a handle and set its value with `steier secret set state_token` or `STEIER_SECRET_STATE_TOKEN`, as for a provider.

Without `state`, steier uses the local file.

`docs/example-store/http` is a complete store for a small HTTP API, and `TestExampleStore` in `cmd/steier/e2e_test.go` applies a project through it against a test server.

## store.js

The store exports two async functions. Each takes one object:

```js
export async function read({ project, stage, config }) {
  return { data, version }
}
export async function write({ project, stage, config, data, version }) {
  return { version }
}
```

- `data` is the stage's state document, a JSON text. `read` returns `null` for both when the stage has no state yet.
- `version` is the store's own name for one stored document, such as an ETag or a generation number. steier keeps it and passes it back unchanged.
- `write` stores `data` only if the stored version still equals `version`, and returns the new version. A `version` of `null` means nothing may be stored yet. On a mismatch, throw an `Error` whose `name` is `E_STATE_CONFLICT`.
- Any other thrown `Error` fails the command with its message, as in a driver.

steier reads the state once when a command starts and writes it after every operation, so `write` runs many times in one apply. Each write names the version the previous one returned. If another run wrote in between, the write fails with `E_STATE_CONFLICT` and the run stops. The operation in flight has happened but is not recorded, and the next apply adopts it by its tag, as after a crash (see "Idempotency" in `docs/providers.md`).

A write that steier started still runs when the command is interrupted, because the change it records has already happened.

Each call runs in a new ajar sandbox that is closed before the call returns, with the same platform as a driver: ajar's core platform, `steier:http` and `steier:fs` (see `docs/providers.md`). The store may import other modules in its folder and nothing outside it. Handles in `config` stay handles in JavaScript, and `steier:http` resolves them in Go when it sends the request. With `STEIER_JOURNAL_DIR` set, each call writes a journal named for the store's folder, such as `http-write-….jsonl`.

## Limits

- Locks are local. steier takes the stage lock on the machine it runs on, and `steier abort` reaches only a run on that machine. Two runs on different machines can start at once. The compare-and-swap on `write` stops whichever writes second, after it may already have changed something. Run one apply per stage at a time.
- Secrets stay local. `secrets.json` is still per machine, so each checkout sets the secrets it needs.
- steier has no command to move state between stores. To switch, copy the document yourself: the local file's contents are what `read` returns.
