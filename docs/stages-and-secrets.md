# Stages and secrets

A stage is one deployment of a project, such as `dev` or `prod`. Each stage has its own state and its own secrets, so one program can run as several independent copies. This guide shows how to add a stage, how to make the program differ between stages, and how to set, use and change secrets.

## Add a stage

Create the stage:

```sh
steier stage new prod
```

```text
created stage prod
```

`steier stage new` adds the name to `stages` in `steier.json`. A stage name is lowercase letters, digits and dashes, and starts with a letter or a digit. List the stages with `steier stage ls`.

## Run a command for a stage

Pass `--stage` to any command that uses a stage:

```sh
steier plan --stage prod
steier apply --stage prod
```

Without `--stage`, a command uses `dev`. A stage that `steier.json` does not list fails with `E_STAGE_UNKNOWN`.

## Make the program differ between stages

`steier.stage` is the stage being planned, as plain text. Branch on it like any other known value:

```js
const size = steier.stage === "prod" ? { cpus: 2, ramGb: 4 } : { cpus: 1, ramGb: 1 }
const web = slicer.vm.VM("web", size)
```

A decision on `steier.stage` is known at plan, so it never cuts the plan.

To give a stage a different provider source, write a conditional on `steier.stage` as the source. [Remote providers and steier.lock](remote-providers.md#use-a-local-folder-in-one-stage) shows how.

## Set a secret for a stage

Read the value from a file or a pipe:

```sh
steier secret set slicer_token --stage prod < ~/.slicer/prod-token
```

```text
stored secret slicer_token for stage prod. STEIER_SECRET_SLICER_TOKEN overrides it.
```

At a terminal, `steier secret set` asks for the value and reads one line, showing it as you type. From a pipe or a file it reads everything, and drops one trailing newline.

steier stores the value in `.steier/stages/<stage>/secrets.json`, a file only you can read. Each machine that runs the stage needs the secret set on it, because steier never writes a secret to the state, even when `steier.json` names a [state store](shared-state.md).

A secret name is letters, digits, `_`, `.` and `-`, up to 128 characters, and starts with a letter, a digit or `_`. steier refuses an empty value.

## Supply a secret from the environment

Set `STEIER_SECRET_<NAME>` for the command:

```sh
export STEIER_SECRET_SLICER_TOKEN="$(cat ~/.slicer/token)"
steier apply --stage prod --yes
```

`<NAME>` is the secret's name in upper case, with each `-` and `.` changed to `_`. The secret `db-password` reads `STEIER_SECRET_DB_PASSWORD`. The variable takes precedence over the value `steier secret set` stored, for every stage. Use it in CI, where no secrets file exists.

## Use a secret in the program

Pass `steier.secret(name)` to a prop or a config key that takes a secret:

```js
const slicer = steier.provider("./providers/slicer", {
  url: "/var/run/slicer/slicer.sock",
  token: steier.secret("slicer_token"),
})

slicer.vm.File("db-env", {
  vm: web.hostname,
  path: "/etc/db.env",
  content: `DB_PASSWORD=${steier.secret("db-password")}\n`,
  mode: "0600",
})
```

`steier.secret` returns a handle, never the value. A prop takes the handle only if its schema marks it `secret` or `secretOk`. `steier schema <type>` shows which props do. You can put a handle inside a template string. Anything else fails the plan:

- Passing a handle to a prop that is neither `secret` nor `secretOk` is `E_SECRET_LEAK`.
- Branching on a handle is `E_SECRET_BRANCH`.
- Computing with a handle, other than joining it into text, is `E_SECRET_OP`.

A plan that only declares resources does not need a secret's value. A read runs at plan, so it needs the secrets in its provider's config. A missing value fails each change that uses it at apply, and the message names the variable to set and the `steier secret set` command to run.

## Change a secret's value

Set the new value, then plan:

```sh
printf 'new-password' | steier secret set db-password --stage prod
steier plan --stage prod
```

Every resource whose props take the secret shows as an update:

```text
  ~   slicer.vm.File:db-env  (steier.js:7)
        {"vm":"vm-16","path":"/etc/db.env","content":{"$join":["DB_PASSWORD=",{"$secret":"secret:db-password"},"\n"]},"mode":"0600"}
  1 change(s). outputs {}
```

steier detects the change from a salted hash of the value that the state keeps for each resource. [How steier works](how-it-works.md#secrets-never-enter-a-javascript-vm) describes the hash.

A secret in a provider's config, such as Slicer's `token`, is a credential. Changing it updates no resource.

A plan saved with `steier plan --out` pins each secret its props take. If one of them changes before `steier apply --plan`, the apply stops before it changes anything:

```text
E_SECRET_ROTATED: secret db-password changed since the plan. Plan again, and the plan shows what takes it as an update
```

## Remove a stage

Delete what the stage holds, then remove it:

```sh
steier destroy --stage prod
steier stage rm prod
```

```text
removed stage prod
```

`steier stage rm` removes the stage from `steier.json` and deletes its directory under `.steier/stages/`, with its secrets. It refuses a stage that still holds resources (`E_STAGE_NOT_EMPTY`), a stage that holds a protected resource (`E_PROTECTED`), and a stage that another stack reads (`E_HAS_CONSUMERS`).

To drop the stage's record of its resources without deleting them, pass `--force`:

```sh
steier stage rm prod --force
```

```text
removed stage prod and forgot 2 resource(s) without deleting them
```

The resources stay live, and steier no longer knows about them.
