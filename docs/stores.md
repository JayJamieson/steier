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

steier reads the state once when a command starts and writes it after every operation, so `write` runs many times in one apply. Each write names the version the previous one returned. If another run wrote in between, the write fails with `E_STATE_CONFLICT` and the run stops, unless that write changed only what a writer without the stage lock may change (see "Writers without the lock"). The operation in flight has happened but is not recorded, and the next apply adopts it by its tag, as after a crash (see "Idempotency" in `docs/providers.md`).

A write that steier started still runs when the command is interrupted, because the change it records has already happened.

Each call runs in a new ajar sandbox that is closed before the call returns, with the same platform as a driver: ajar's core platform, `steier:http` and `steier:fs` (see `docs/providers.md`). The store may import other modules in its folder and nothing outside it. Handles in `config` stay handles in JavaScript, and `steier:http` resolves them in Go when it sends the request. With `STEIER_JOURNAL_DIR` set, each call writes a journal named for the store's folder, such as `http-write-….jsonl`.

## Locking and abort

With a store, the stage lock is a lease kept in the state document itself. Every store gets a lock that works across machines, with no function of its own:

```json
"lease": { "holder": "9f2c61d0a4b3e817", "pid": 4242, "host": "ci-7",
           "acquired": "2027-01-02T10:00:00Z", "expires": "2027-01-02T10:05:00Z", "abort": true }
```

- Taking the lock is a `write` that adds a lease when the document has none, or when its lease has expired. If another run holds a live lease, the command fails and names that run's process, host and run ID, and when its lease runs out.
- The holder renews its lease with a new `expires` five minutes ahead. Every save of the state renews it, and so does a write a minute after the last one. Between writes the holder `read`s the store every 15 seconds, and once more before each round and each deletion.
- `steier abort`, from any machine, reads the document and writes it back with `abort: true`, changing nothing else. The holder sees this at its next read or save, and stops dispatching once the changes in flight finish.
- Releasing the lock writes the document without the lease. A run that crashes leaves its lease in place. The first run after the lease expires takes it over, and says whose lease it took. That run adopts the crashed run's change in flight by its tag.
- When a write finds that the version moved, the holder reads the document again and follows the rule in "Writers without the lock": an abort or a consumer record is merged and the write made again, a lease that now belongs to another run is `E_LOCK_LOST`, and any other change is `E_STATE_CONFLICT`.
- A holder that cannot reach the store keeps trying. Once its lease has expired by its own clock, it counts the lock as lost.

`steier status` shows the holder and when its lease expires, or that an expired lease is waiting to be taken over.

`expires` is written by the holder's clock and compared against the clocks of other machines. If another machine's clock runs more than four minutes ahead of the holder's (the five-minute lease less the one-minute renewal), it can see a live lease as expired and take it over. The holder finds out at its next read, within 15 seconds, and stops. The compare-and-swap keeps the holder from overwriting the new holder's state, but both runs may have called providers in the meantime. Keep machines that share a store on NTP. A clock that runs behind only makes the others wait longer for a crashed run's lease.

The local state file keeps a `flock` on `.steier/stages/<stage>/lock` instead. The system releases it the moment the process dies, so a crash never leaves the stage locked, and a local run makes no extra writes for its lock. `steier abort` there writes a marker file next to it.

## Writers without the lock

Two writers change a stage's state document without holding its stage lock, each with one `read` and one compare-and-swap `write`:

- `steier abort`, from any machine, sets `lease.abort`.
- Another project's apply that reads this stage's outputs with `steier.outputs` records itself in `consumers`, and takes its record out again once it stops reading them. That run loads this folder from this project, and resolves the handles in `config` with this project's secrets for the stage.

`lease.abort` and `consumers` are the foreign fields. Each writer changes its own field and keeps every other one as stored, fields this steier does not know included, so a consumer's record leaves the holder's lease intact. When a write of the stage's own run fails with `E_STATE_CONFLICT`, the run reads the document again and compares it with its last write, or with a write whose result it never heard but the store kept:

- Only the foreign fields differ: the run takes the stored consumers, and the abort flag when the lease is its own, and writes again on top. Neither write fails the save.
- The run holds a lease, and the stored lease is another run's or gone: the run has lost the lock. That save and every later one fail with `E_LOCK_LOST`, the run stops before its next round, and it never writes over the new holder's state.
- Anything else changed: the save fails with `E_STATE_CONFLICT`.

The rule is the same for the local state file, where the foreign writer is another project's apply on the same machine.

## Limits

- Secrets stay local. `secrets.json` is still per machine, so each checkout sets the secrets it needs.
- steier has no command to move state between stores. To switch, copy the document yourself: the local file's contents are what `read` returns.
