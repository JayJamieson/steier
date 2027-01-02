# Share state between machines

By default, each stage keeps its state in `.steier/stages/<stage>/state.json`, on the machine that ran `steier apply`. A second laptop or a CI runner does not see it. To share a stage's state, name a state store in `steier.json`. steier then reads and writes the state through the store, and the stage lock becomes a lease in the stored document, so a run on one machine locks out the others.

steier ships no store. [Write a state store](stores.md) builds one, and [`docs/example-store/http`](https://github.com/JayJamieson/steier/tree/main/docs/example-store/http) is a store for a small HTTP API that you can copy if your server speaks it.

## Point the project at a store

1. Copy the store folder into the project, such as `stores/http`, and commit it.
2. Add `state` to `steier.json`, with a secret handle for each credential:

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

3. Set the store's secret for each stage, on each machine:

    ```sh
    steier secret set state_token --stage dev < state-token.txt
    steier secret set state_token --stage prod < state-token.txt
    ```

4. Run `steier status` to check that steier can read the store.

The store applies to every stage. `store` is a path from the project directory and starts with `./` or `../`. If a stage already has local state, move it into the store before you add `state`, as [Write a state store](stores.md#move-existing-state-into-the-store) describes.

## Set secrets on each machine

Secrets never go into the store. Each machine keeps its own in `.steier/stages/<stage>/secrets.json`, so set every secret the program and the store use on each machine that runs it. On a CI runner, set `STEIER_SECRET_<NAME>` instead, such as `STEIER_SECRET_STATE_TOKEN`. The variable takes precedence over a stored secret.

## Wait for or stop another run

`apply`, `destroy`, `refresh --write` and `stage rm` take the stage lock. `plan` and `status` do not. A command that finds the lock held fails with `E_LOCKED`, and names the run that holds it:

```text
steier: E_LOCKED: another run holds the stage lock: stage dev is in use by process 4242 on ci-7 (run abc123), whose lease runs until 2027-01-02T12:59:30Z. ...
```

`steier status` shows the same holder:

```text
locked by process 4242 on ci-7 (run abc123) since 2027-01-02T12:54:30Z, lease until 2027-01-02T12:59:30Z
```

To stop that run from any machine, run:

```sh
steier abort --stage dev
```

The run reads the store every 15 seconds, and once more before each round. When it sees the request, it lets the changes in flight finish and dispatches nothing more. `steier abort` with no run holding the lock fails with `nothing to abort`.

## Recover from a crashed run

A run that crashes leaves its lease in the document. The lease expires 5 minutes after the run's last write. Until then, other runs fail with `E_LOCKED`, and `steier status` shows the lease. After it, `steier status` says the lease expired, and the next run takes the lock over:

```text
took over the stage lock of process 4242 on ci-7 (run abc123), whose lease expired at 2027-01-02T12:49:35Z. A change it made and did not record is adopted by its tag.
```

The new run finds what the crashed run created but did not record by its tag, as [How steier works](how-it-works.md) describes, so run `steier apply` again.

## Handle a lost lock or a conflict

- `E_LOCK_LOST` means another run took over this run's lease, or this run could not renew it before it expired. The run stops before its next round and never writes over the new holder's state. Run `steier apply` again once the other run ends.
- `E_STATE_CONFLICT` means another writer changed the document since this run read it, and changed more than `consumers` or `lease.abort`. Run the command again once the other writer has finished.

## Keep clocks in sync

The run that holds the lease writes `expires` by its own clock, and other machines compare it with theirs. A run renews its lease a minute after each write and sets it to expire 5 minutes after that write. So if another machine's clock runs more than 4 minutes ahead of the holder's, that machine sees a live lease as expired and takes it over. The holder finds out at its next read, within 15 seconds, and stops. The compare-and-swap write keeps the holder from overwriting the new holder's state, but both runs may have called providers in the meantime.

Run NTP on every machine that shares a store. A clock that runs behind only makes that machine wait longer for a crashed run's lease.

## Read another stack that uses a store

A program that reads another stack with `steier.outputs` opens that stack's store through the other project's `steier.json`, from the other project's directory, with the other project's secrets for that stage on this machine. Every machine that applies the reading project needs the other project checked out at the path the program names, and that stack's store secrets set, either in the other project's `.steier` or in `STEIER_SECRET_<NAME>`. [Read another stack's outputs](stacks.md) covers the rest.

## Without a store

Without `state`, the stage lock is an operating system lock on `.steier/stages/<stage>/lock`. The system releases it when the process dies, so a crashed run never leaves the stage locked. `steier abort` writes a marker file next to it, which the run checks before each dispatch. This lock and the local state file need a Unix system. See [Limitations](limitations.md).
