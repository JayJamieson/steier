# Read another stack's outputs

A stack is one stage of one project. One stack can read the outputs of another, so that a project that runs an application can use the database address that a `core` project exported. This guide shows how to export outputs, read them, and change or remove a stack that others read.

The examples use two projects side by side:

```text
infra/
  core/   steier.json, steier.js   makes the database VM
  app/    steier.json, steier.js   makes the web VM and reads core's outputs
```

## Export outputs from the producing stack

Export each value with a named export from `core/steier.js`:

```js
const db = slicer.vm.VM("db", { cpus: 1, ramGb: 2 })
export const dbIp = db.ip
export const region = "nz"
```

An apply that converges saves the outputs in the stage's state. `steier status` shows them.

## Read them from the consuming stack

Call `steier.outputs` with the other project's directory and a stage, in `app/steier.js`:

```js
const core = steier.outputs("../core", { stage: steier.stage })
const web = slicer.vm.VM("web", { cpus: 1, ramGb: 1 })
slicer.vm.File("env", { vm: web.hostname, path: "/etc/app.env", content: `DB=${core.dbIp}\n` })
export const region = core.region
```

The path is the other project's directory from this one's, and starts with `./` or `../`. `{ stage: steier.stage }` reads the stage with the same name as the one being planned. To read a fixed stage, name it, such as `{ stage: "prod" }`. To read another stage of this project, pass `"."` as the path.

The values are known at plan, so the program can branch on them and compute with them.

## Apply the producer first

Apply `core`, then plan `app`:

```sh
(cd core && steier apply)
(cd app && steier plan)
```

The plan lists the stack it reads and the outputs it uses:

```text
  reads ../core@dev: dbIp, region
  +   slicer.vm.VM:web  (steier.js:6)
        {"cpus":1,"ramGb":1}
  +   slicer.vm.File:env  (steier.js:7)
        {"vm":{"$pending":"slicer.vm.VM:web.hostname"},"path":"/etc/app.env","content":"DB=192.168.137.8\n"}
  2 change(s). outputs {"region":"nz"}
```

If `core` has nothing deployed in that stage, the plan of `app` fails:

```text
E_STACK_GONE at steier.js:5: ../core@dev: nothing is deployed in stage dev of core. Apply it first
  fix: apply that stack first, or fix the path or stage
```

steier does not apply stacks in order for you. Apply producers before their consumers, and never two stacks at once. In CI, run them as ordered steps.

## See which stacks read which

`steier status` in the consumer lists what it reads:

```text
reads ../core@dev (core@dev): dbIp, region
```

`steier status` in the producer lists who reads it:

```text
read by ../app@dev (app@dev): dbIp, region
```

An apply of the consumer records it in the producer's state, with the outputs it uses, before it changes anything.

## Change an output that another stack reads

Change the value in the producer and apply it. The consumer sees the new value as ordinary changes at its next plan.

A plan of the consumer saved before the change is stale. `steier apply --plan` fails:

```text
E_PLAN_STALE: output region of ../core@dev changed since the plan. Plan again
  fix: plan again, and apply the new plan
```

An output that the consumer does not use can change without making its plans stale.

## Remove an output or a stack that another stack reads

A producer cannot stop exporting an output that a consumer uses. Its plan fails:

```text
E_HAS_CONSUMERS: the program no longer exports an output another stack reads: app@dev (../app) uses region. Change that stack to stop reading it and apply it first
```

Change the consumer to stop reading the output and apply it, then change the producer.

For the same reason, `steier destroy` and `steier stage rm` refuse a stack that another stack reads:

```text
E_HAS_CONSUMERS: app@dev (../app) read this stack's outputs. Destroy them, or change them to stop reading it, first
```

Destroy the consumer first, or change it to stop reading the producer and apply it. Either one removes its record from the producer.

## Pass a secret between stacks

An output that holds a secret handle is not passed to another stack. Reading it fails with `E_SECRET_OUTPUT`. Set the secret in the consuming stack with `steier secret set`, and use `steier.secret` there. [Stages and secrets](stages-and-secrets.md) shows how.

## Avoid cycles

Two stacks that read each other, directly or through other stacks, fail with `E_STACK_CYCLE`, and so does a stack that reads its own stage. Move what they share into a third stack that both read.

## Read a stack on another machine

`steier.outputs` reads the other stack's state through the store its `steier.json` names. With local state, both projects must be on the same machine. To read a stack that another machine applies, give both projects a shared state store, as [Share state between machines](shared-state.md) shows.
