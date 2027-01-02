# How steier works

## The pieces

```text
 steier.js                       providers/slicer/                   Slicer daemon
 (what should exist)             schema.json                         (unix socket)
        │                        driver.js   (async JS)                    ▲
        │ read once                    │                                   │
        ▼                              │                                   │
 ┌─────────────────────┐               │                                   │
 │ rewriter sandbox    │               │                                   │
 │ acorn + rewrite.js  │               │                                   │
 │ if (x)  → __d.test  │               │                                   │
 │ a === b → __d.op    │               │                                   │
 │ `${x}`  → __d.tpl   │               │                                   │
 │ steier.provider(s)  │── sources ────┤ folders opened once               │
 │   → __d.provider    │   for stage   │                                   │
 └─────────┬───────────┘               │                                   │
           │ rewritten files, in memory│                                   │
           ▼                           ▼                                   │
 ┌──────────────────────────┐   ┌──────────────────────────────┐          │
 │ plan sandbox (per pass)  │   │ driver sandbox (per call)    │          │
 │ prelude.js:              │   │ driver.js                    │          │
 │  steier.provider(...)    │   │   import "steier:http" ──────┼── Go ────┘
 │  pending values = Proxy  │   │   import "steier:fs"         │   resolves secrets,
 │  __d helpers decide      │   │   (one promise per request)  │   redacts responses
 │  cuts end the pass       │   └──────────────▲───────────────┘
 └─────────┬────────────────┘                  │
           │ declarations, cuts, reads         │ apply / refresh / destroy / read
           ▼                                   │
 ┌─────────────────────────────────────────────┴──┐
 │ Go engine (internal/engine, internal/apply)    │
 │  plan:  run passes, serve reads, previews      │
 │  apply: run ready changes in parallel, save    │
 │  state: .steier/stages/<stage>/state.json or a │
 │         store folder, written after each op    │
 └────────────────────────────────────────────────┘
```

A source is a folder of the project, or a remote one that `steier lock` pinned (see "Providers from elsewhere"). A provider folder may also hold `components.js`, which runs in the plan sandbox with the program (see "Components run with the program"). The engine talks to providers through one Go interface, `internal/provider.Provider`. Its only production implementation is `internal/jsdriver`, which runs a provider folder. Tests use a small Go implementation, `internal/fakeprovider`, through the same interface.

## One pass of the program

```text
 state.json ──► prelude: each output is KNOWN (from state, with provenance)
                           or PENDING (a Proxy that remembers its resource)

 const web = slicer.vm.VM("web", {...})      → declare: action create | same | update | replace
 content: `WEB_URL=http://${web.ip}/`        → __d.tpl makes {"$join": ["WEB_URL=http://", {"$pending": "…web.ip"}, "/"]}
 if (web.ip === "x") ...                     → __d.test on a pending value → BOOLEAN CUT → rerun with true and false (previews)
 web.ip.slice(0, 3)                          → Proxy trap → PLAIN CUT, the pass ends at that line
 web.ip.startsWith("10.")                    → a question, as web.ip === "x" is: cut where it decides or is used
 { ...web.disks }                            → __d.copy: a pending list copied is a pending object, the same ref
 slicer.groups.getGroup({ name })            → READ CUT → Go runs the read off the owner goroutine, checks it fits the
                                                read's result type, caches it, reruns. Args known only after apply:
                                                the result is PENDING, typed by the schema's result when it has one
 steier.asset("files/index.html")            → ASSET CUT → Go hashes the file or folder off the owner goroutine, caches it, reruns
 VM("db", {...}, { adopt: "vm-3" }), no row   → IMPORT CUT → Go runs driver.import off the owner goroutine, caches it,
                                                reruns; the declaration is planned against what is live as if it were the row
 steier.outputs("../core", { stage })        → STACK CUT → Go reads core's state through its store off the owner goroutine,
                                                caches it, reruns; each output read is plain data and a pin
```

A boolean cut names its question, `{ value, ask, operand }`, such as `{ value: "…web.ip", ask: "eq", operand: "x" }`. Plan runs a preview for each answer, breadth first, and passes the answers so far to the prelude as assumptions:

```text
 assume [{ key, question, answer }]   → a decision asking the same question takes the answer
                                      → one an answer settles is answered: eq x "prod" = true makes truthy x true
                                        and eq x "dev" false; truthy x = false makes x "" (a number 0, a read null)
 each preview that cuts again         → one more combination; a fifth is a PLAIN CUT, with no previews
```

A cut is a Go host function that panics. ajar poisons that pass's sandbox, so no `try`/`catch` in the program can swallow it.

## apply is a loop over the same program

For `examples/lab`:

```text
 round 1  pass: VM web, VM client are ready; everything else holds $pending      → create 2 VMs (parallel), save
 round 2  pass: hostnames and IPs now KNOWN from state → nginx Exec, env File ready → run, save
 round 3  pass: index.html File ready (dependsOn nginx)                           → copy in, save
 round 4  pass: probe Exec ready (trigger = page sha256)                          → curl web from client, save
 round 5  pass: Download ready (trigger = probe stdout)                           → copy out to out/probe.html, save
 round 6  pass: every declaration is "same" and the pass is complete              → delete orphans, converged
```

A change is ready when its props hold no `$pending` and none of its dependencies changes in the same round. Running apply again finds everything "same" and does nothing. A VM lost from the state is found again by its `steier=<project>/<stage>/<key>` tag.

Resource options add four changes that call no provider:

```text
 move     renamedFrom found the row under its old key. A round of its own, before anything else:
          the row takes the new key, keeps its gen, and other rows' deps and depGens follow it
 mark     only protect, retain, timeouts or retry changed: the row records it
 forget   a retained row left the program, or met a destroy: drop the row, name the physical ID
 adopt    a key with no row adopts what import found: record it as the row, with a new gen. An update
          or replace planned against it runs right after, in the same change. What depends on it waits
```

What leaves the program is decided once a pass is complete, before any change runs. A protected row among it, retained or not, stops the run with `E_PROTECTED`, and so does a replace of one in the pass. The row's flag counts, not the program's, so taking `protect` off is a deploy of its own. A moved row keeps what its provider made under the old key: a moved VM keeps the tag of its old key, so it is not found again by tag if lost from the state.

Each Apply and Delete a change makes runs within its resource's limits:

```text
 timeouts   option → the type's in schema.json → the provider's own (20 minutes for a driver)
            a context deadline around the call. Past it: E_TIMEOUT, not tried again; the next apply picks it up
 retry      an error whose code schema.json lists as transient is tried again, up to attempts tries,
            waiting 1s, 2s, 4s ... up to 30s between them. Ctrl-C or steier abort stops the waiting
 a dropped resource, and destroy, use the limits its row recorded
```

## Keeping apply honest

```text
 plan --out p.json    fingerprint = sha256(rewritten source + provider schemas + each provider's source, pin and folder digest + stage + state
                                     + pins: sha256 of each other stack's output the plan used)
                      secrets     = a pin of each secret the plan's props take, never the value
                      branches    = one set of (key → action) per preview path
 apply --plan p.json  a secret's pin no longer matches           → E_SECRET_ROTATED naming it, exit 1
                      a pinned output reads differently now      → E_PLAN_STALE naming it, exit 1
                      fingerprint differs                        → E_PLAN_STALE, exit 1
                      a round's changes fit no approved branch   → incomplete, exit 3, prints the next plan
                      (an approved replace also permits an update, and either a mark)
                      a move is keyed by its old key, so a move and an update of the new key fit one branch
                      an adopt is keyed "<key>@<physical>", and its update or replace by the key
```

A plan's reads and imports are not in the fingerprint: apply runs them again. When an import finds the thing changed since the plan, the adoption may need an update or a replace the plan did not show, and the branch check stops the run before it.

At a terminal, `apply` without `--plan` shows the plan, asks, and then holds the run to what it showed in the same way.

## Components run with the program

```text
 providers/notes/components.js      rewritten like a program file, as are the folder's modules it imports
   import "./lib/list.js"           → .providers/notes/lib/list.js in the plan sandbox's module FS
   import "../../steier.js"         → E_IMPORT: an import stays inside the provider's folder
   steier.provider(...)             → E_PROVIDER_SOURCE: a component uses the instances its caller passes
 __entry.js                         imports every provider's components.js, then steier.js
 notes.Thread("launch", args)       → steier.component("launch", () => Thread("launch", args, notes))
 locations                          .providers/notes/ reads as providers/notes/, or as the fetched source
```

A provider's components run in the plan sandbox, not in a driver sandbox, because they declare resources: cuts, pending values and the secret rules apply inside them exactly as in the program. A fetched provider's components come from the cache folder its pin loads. The saved plan's fingerprint covers them twice, in the rewritten source and in the provider folder's digest.

## Providers from elsewhere

```text
 steier lock      every source of every steier.provider call, in every stage, read without running the program
                  github.com/o/r/p@ref → GET /repos/o/r/commits/<ref> → commit
                                         GET /repos/o/r/tarball/<commit> → the folder p
                  https://h/x.tgz      → GET → the folder, or the one folder wrapping it
                  unpack (no absolute path, no .., no link out, size limits) → digest → cache/providers/<digest>/
                  steier.lock          source → { name, commit, sha256 }. A pinned source keeps its pin
 lock --update    resolves every remote source again: a branch moves to its current commit
 plan, apply ...  source → its pin (none: E_PROVIDER_UNLOCKED) → the cached folder, if it has the pinned digest,
                  or a fetch of the pinned commit or URL, which must have it. Otherwise E_LOCK_MISMATCH
 state            providers: name → { dir } or { source, commit, sha256 }: destroy fetches a dropped one by it
```

Only `steier lock` resolves a ref. Other commands may fetch, but only what a pin names, and the digest decides whether it is what was pinned, so a fresh checkout or a CI runner needs no extra step. The cache is `$STEIER_CACHE_DIR` or `steier` in the user's cache directory, and is keyed by digest, so projects and worktrees share one copy of a provider. A folder of the project has no pin. It is versioned with the program, and the fingerprint of a saved plan covers its files.

## Generations: a recreated thing reaches what depends on it

```text
 row.gen        bumps on create or replace, stays on update and on a move
 row.depGens    each dependency's gen when this row was applied

 client VM replaced, Slicer reuses hostname vm-2  → client-env props are byte-identical
 but depGens["slicer.vm.VM:client"] ≠ client.gen  → "same" becomes "update", the file is rewritten
```

## Drift

```text
 refresh           driver.refresh per row: VM by tag, File by sha256 on the VM, Exec/Download by VM existence
                   =  clean    ~  drift (row.drifted with --write → next plan updates it)    !  gone (--write drops the row)
 refresh --check   exit 0 clean, 1 a refresh failed, 2 drift or gone
 refresh --write   then apply converges: gone things are recreated, their dependents follow through generations
```

## Other stacks

```text
 app/steier.js   steier.outputs("../core", { stage: "dev" })
        │ STACK CUT { path: "../core", stage: "dev", key: "../core@dev" }
        ▼
 Go   open ../core/steier.json → stage dev → core's store (state.json, or its store.js with core's secrets)
      read state.outputs         nil → E_STACK_GONE
      walk state.reads, and theirs, back to app@dev  → E_STACK_CYCLE
      redact with core's secrets → Lookups.Stacks["../core@dev"]
        ▼
 prelude   a read-only Proxy: core.dbIp → __use("../core@dev", "dbIp") → the value, plain
           core.nope → E_OUTPUT_MISSING at that line   a $secret inside → E_SECRET_OUTPUT
        ▼
 plan      pins["../core@dev"]["dbIp"] = sha256 of the value, in the view, the saved plan and the fingerprint
```

Each stage's state records three things for this:

```text
 outputs     what steier.js exported at the last converged apply; cleared by destroy
 reads       [{ path, stage, project, outputs }] the stacks this stage may hold a record in
 consumers   { "../app@dev": { project, outputs } } the stacks that read this one, keyed by their
             directory from this one's and their stage. Their applies write it; this stage's runs never do
```

An apply keeps the consumers true:

```text
 before a round runs       add the reads so far to this stage's reads, then join them into each
                           producer's record: read, change consumers, compare-and-swap write through its store
 converged                 each producer's record names exactly the outputs the final pass used,
                           producers no longer read drop the record, then reads and outputs are saved
 destroy                   every producer drops the record, then reads and outputs are cleared
 producer plan or apply    an output a consumer uses missing from the complete pass → E_HAS_CONSUMERS
 producer destroy, rm      any consumer → E_HAS_CONSUMERS
```

The reads go into the consumer's own state before the record goes into the producer's, and the record comes out before the reads do, so a run that stops between the two can always release what it claimed. No lock on the other stack is taken. `consumers` is a foreign field, one a writer without the stage lock may change: a producer's own run that finds its store written by a consumer in the meantime takes the new consumers and writes again, so recording a consumer never stops the producer's apply (see "Stages and locks").

## Secrets never enter a JavaScript VM

```text
 program   steier.secret("api_token")            → a handle: {"$secret": "secret:api_token"}
 state     props and config keep the handle      → no value on disk
 driver    passes the handle to steier:http      → no value in the driver VM (checked with ajar's journal)
 Go        provider.Text decodes string | handle | $join, reads STEIER_SECRET_API_TOKEN or the stage's
           secrets.json, and puts the value in the request it sends. Everything returned to JavaScript
           has every known secret value replaced with ***.
```

A secret a resource's props take is pinned, in Go, never in a VM:

```text
 pin       "pbkdf2-sha256:<iterations>:<salt>:<key>"  = PBKDF2-HMAC-SHA256(value), 100,000 iterations,
           salt from the project, the stage and the secret's name
 row       secrets: { name → pin } of what its props take, as last applied. A pin that still matches is kept
 plan      a row whose pin no longer matches its secret's value → "same" becomes "update"
 saved     secrets: { name → pin } of every secret the plan's props take
 apply     --plan: a pin that no longer matches → E_SECRET_ROTATED, before anything runs
```

A secret in a provider's config, such as Slicer's token, is a credential and is not pinned: changing it changes no resource. A pin says nothing about the value to someone without a guess. It does let someone holding the state or a saved plan test a guess, so each guess costs 100,000 iterations of HMAC-SHA256. A random token is out of reach, but a short or common password can still be found. The salt comes from the project, the stage and the secret's name. So every row that takes one secret holds one pin, and steier derives it once per command. A table of guesses made for one stage serves no other. Two rows with one pin take the same secret, which their handles already say. Use random secrets, and keep saved plans where the state is kept. A row applied before steier pinned secrets has no pin until its next update.

Another stack's output that holds a handle stays in that stack: its handle would name a secret of the other stage, resolved from that stage's secrets, so the reading program fails with `E_SECRET_OUTPUT` instead.

A program cannot branch on a secret (`E_SECRET_BRANCH`), compute with one (`E_SECRET_OP`), or pass one to a field the schema does not mark `secret` or `secretOk` (`E_SECRET_LEAK`).

## Stages and locks

Each stage has its own directory under `.steier/stages/<stage>/` with `state.json`, `secrets.json` (mode 0600) and a lock file. A command that changes a stage takes the stage lock and refuses to start while another run holds it. `steier abort` asks the holder to stop after its current operation.

```text
 local state file  flock on .steier/stages/<stage>/lock, released by the system if the process dies
                   steier abort writes .steier/stages/<stage>/abort, checked before each dispatch
 state store       a lease in the state document: { holder, pid, host, acquired, expires, abort }
   take            write(doc + lease)                  none there, or it expired
   renew           every save, and a write 1m after the last; a read every 15s and before each dispatch
   abort           any machine: write(doc, lease.abort = true)
   release         write(doc without the lease)        a crashed run's lease expires after 5m
```

A save that meets `E_STATE_CONFLICT`, on either store, reads the document again and compares it with its last write. Two writers change it without the stage lock, each keeping every other field as stored: `steier abort` on a state store sets `lease.abort`, and another stack's apply writes `consumers`.

```text
 only lease.abort and consumers differ       → take them, write again on top
 this run's lease is another run's, or gone  → E_LOCK_LOST, the run stops, never overwrites
 anything else                               → E_STATE_CONFLICT, the run stops
```

`internal/state/merge.go` holds the rule.

The State's mutex guards the rows, the store's version and the lease, so a renewal and a save take turns and never conflict with each other. `expires` is the holder's clock read by other machines' clocks. [Keep clocks in sync](shared-state.md#keep-clocks-in-sync) says what clock skew does.

## State stores

```text
 steier.json  "state": { "store": "./stores/http", "config": {...} }
 command start   store.js read  → { data, version }       held by the run
 each operation  store.js write(data, version) → { version }
                 another writer got there first → merged, or the run stops, as in "Stages and locks"
```

Without `state` in `steier.json`, the store is `state.json`, and its version is the file's SHA-256. Its write compares and renames under a flock on `state.json.lock`, because another project's apply writes `consumers` there while this stage's run saves. A store folder runs like a driver, one sandbox per call. The stage lock lives in the stored document, as above, and secrets stay local. The [state store API](store-api.md) is the contract.

## Errors and their fixes

```text
 internal/diag/catalog.go   code → { when, fix }   the fix may name {stage}
   prelude fail(code, message, at, fix)          a site that knows better: the nearest name, the call to make
   driver  throw E_OWNED "...\nfix: adopt it with { adopt: \"vm-3\" }"   the provider's own fix
   Go      provider.WithFix(err, fix)
 diag.New(code, at, message, fix)  → fix empty: the catalog's, with the stage filled in
 load    rewrite.js returns { error: { code, at, message } }   E_SYNTAX where acorn stops, E_PROVIDER_SOURCE
         each import from steier.js on, followed               E_IMPORT: not ./ or ../, or no .js file the load read
         provider.WithAt(err, at)        → diag.FromError's at, the file and line
 pass    an uncaught throw                → E_PROGRAM at the topmost frame of the program or a component (stackAt)
 plan --json    { plan, saved, diagnostics: [{ code, at, message, fix }] }   each rule a pass broke, previews too
                plan: { complete, summary: { create: 7 }, changes, stop, previews, outputs }
 apply --json   { status, ..., diagnostics: [{ code, at, key, message, fix, blocked }] }  one per failed change
                blocked: the keys left undone because they wait on it. A delete waits for its dependents
 terminal       the message, then "  fix: ..." under it
```

The rewriter keeps every line of a file at its number, a template that spans lines included, so a stack through the rewritten code names the line the author wrote. A file nothing imports is rewritten, so a syntax error in it fails the load and `steier lock`, but its imports are not followed.

A code with no catalog entry fails `TestEveryCodeHasAnEntry`, which reads every code in the source, and the Errors table of [the reference](reference.md#errors) is made from the catalog by `go test ./internal/diag -update`. An error with no code is `E_FAILED`.
