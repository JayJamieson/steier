# CLI

```text
steier <command> [arguments] [flags]
```

`cmd/steier` defines every command on this page. `steier --help` prints the list, and `steier <command> --help` prints one command's flags.

## Flags every command takes

| Flag | Default | Meaning |
| --- | --- | --- |
| `--dir <project>` | `.` | The project directory, the one that holds `steier.json`. |
| `--json` | off | Print one JSON document to stdout and nothing else there. Errors are JSON too, except an unknown command or flag. `apply` and `destroy` never ask before they change anything with `--json`, but `secret set` still prompts for the value at a terminal. |

Commands that use a stage also take this flag:

| Flag | Default | Meaning |
| --- | --- | --- |
| `--stage <name>` | `dev` | The stage to act on. It must be one that `steier.json` lists, or the command fails with `E_STAGE_UNKNOWN`. |

The stage commands are `plan`, `apply`, `destroy`, `refresh`, `status`, `schema`, `secret` and `abort`. `init`, `reference`, `stage` and `lock` reject `--stage`.

A flag may come between arguments or after them, as in `steier stage rm prod --force`. Before the command, only `--dir`, `--stage` and flags that take no value may come, as in `steier --dir web plan`. steier reads the word after any other flag, such as `--out` or `--plan`, as the command, so `steier --out plan.json plan` is an unknown command. A flag takes one dash or two. An unknown flag is a usage error, with exit code 2.

`steier --version`, `steier -version` and `steier version` print the version. `steier --help`, `steier -h` and `steier help` print the usage to stdout and exit 0. `steier` with no command prints the usage to stderr and exits 2.

## Questions at a terminal

`apply` and `destroy` ask before they change anything when all of these hold:

- stdin is a terminal,
- neither `--yes` nor `--json` is given, and
- for `apply`, `--plan` is not given.

Anywhere else, such as in CI or with stdin from a pipe, they go ahead without asking. An answer other than `y` or `yes` changes nothing and exits 1.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | The command did what it was asked. |
| 1 | The command failed, the program broke a rule, or you answered no. |
| 2 | A usage error, such as an unknown command, an unknown flag or a missing argument. Also `refresh --check` when it found drift. |
| 3 | `apply` stopped because the next step went past the plan you approved. The output holds the next plan. |

## Errors

Without `--json`, an error that stops a command before it runs prints to stderr, led by its code, with the next step under it:

```text
steier: E_STAGE_UNKNOWN: project web has no stage nope (it has dev). steier stage new nope creates it
  fix: run steier stage new nope, or pass a stage steier stage ls lists
```

With `--json`, the same error goes to stdout:

```json
{
  "code": "E_STAGE_UNKNOWN",
  "diagnostics": [
    {
      "code": "E_STAGE_UNKNOWN",
      "message": "project web has no stage nope (it has dev). steier stage new nope creates it",
      "fix": "run steier stage new nope, or pass a stage steier stage ls lists"
    }
  ],
  "error": "E_STAGE_UNKNOWN: project web has no stage nope (it has dev). steier stage new nope creates it"
}
```

`code` is left out when the error has none. A usage error that a command reports, such as `steier stage` with no subcommand, and an error of `schema` or `abort` that names what is missing, print only `{ "error": "..." }`. An unknown command and an unknown flag print plain text to stderr and nothing to stdout, even with `--json`.

A plan that breaks a rule, and a change that fails during `apply` or `destroy`, are part of the command's normal output instead. They print to stdout, or go in `diagnostics` with `--json`. Each diagnostic is `{ code, at, key, message, fix, blocked }`, and `at` and `key` are left out when empty. [The reference](reference.md#errors) lists every code.

Log lines from providers, and the warning when a run takes over an expired lease, go to stderr.

## init

```text
steier init [<dir>]
```

Makes a directory a project with the stage `dev`. `<dir>`, when given, takes the place of `--dir`. The directory is created if it does not exist.

`init` writes `steier.json` with the directory's name as the project's name, a `steier.js` that plans as it is, and a `.gitignore` that holds `.steier/` and `out/`. It leaves an existing `steier.js` alone, and adds only the missing lines to an existing `.gitignore`. It fails on a directory that already has a `steier.json`.

```text
initialized project web in /home/you/web with the stage dev.
next: steier plan shows what apply would do. steier reference lists what steier.js can say.
```

`--json` prints `{ "dir": "<absolute path>", "project": { "name": "web", "stages": ["dev"] } }`.

## reference

```text
steier reference
```

Prints [the reference](reference.md) of what a program can say, as Markdown. The text is compiled into the binary. `--json` prints `{ "reference": "<the Markdown>" }`.

## stage

```text
steier stage new <name>
steier stage ls
steier stage rm <name> [--force]
```

`stage new` adds a stage to `steier.json`. A name is lowercase letters, digits and dashes, starts with a letter or a digit, and is at most 63 characters.

`stage ls` prints each stage on its own line. `--json` prints `{ "stages": [...] }`.

`stage rm` removes a stage from `steier.json` and deletes `.steier/stages/<name>/`, with the stage's secrets. It takes the stage lock. It refuses a stage that holds resources (`E_STAGE_NOT_EMPTY`), holds a protected resource (`E_PROTECTED`), or has another stack reading it (`E_HAS_CONSUMERS`).

| Flag | Meaning |
| --- | --- |
| `--force` | Remove the stage anyway. steier forgets its resources, leaves them live, and empties the stage's state in its store. |

`--json` prints `{ "created": "<name>" }` for `new`, and `{ "removed": "<name>", "forgotten": <n> }` for `rm`.

## lock

```text
steier lock [--update]
```

Pins every remote provider source that the program names, in any stage, in `steier.lock`. It reads the sources without running the program. It is the only command that resolves a ref to a commit.

A source with a pin keeps it. A source without one is resolved and pinned. A pin that no source names is dropped. When the program names no remote source and the project has no `steier.lock`, `lock` writes none.

| Flag | Meaning |
| --- | --- |
| `--update` | Resolve every remote source again, moving each branch to its current commit. |

Each line names the action, the source and the pin:

```text
pinned   github.com/acme/providers/slicer@main  slicer at b89376cd53da, sha256 62aeef6af6bd
updated  github.com/acme/providers/slicer@main  slicer at 9b5f83677769, sha256 ea4e9bc8f327
         was slicer at b89376cd53da, sha256 62aeef6af6bd
```

The action is `pinned`, `kept`, `updated` or `dropped`. `--json` prints `{ "changes": [ { "source", "action", "pin": { "name", "commit", "sha256" }, "was" } ] }`, where `was` is the old pin of an `updated` source. `changes` is `null` when there are none.

See [Remote providers and steier.lock](remote-providers.md).

## plan

```text
steier plan [--out <file>] [--stage <name>]
```

Runs the program against the stage's state and prints what `apply` would do. It changes nothing and takes no lock.

| Flag | Meaning |
| --- | --- |
| `--out <file>` | Save the plan to `<file>`, for `apply --plan`. A plan that fails is not saved. |

Each change is one line with a sign, the key and the line of the program that declares it, then the props:

| Sign | Action |
| --- | --- |
| `+` | create |
| `~` | update |
| `-/+` | replace |
| `-` | delete |
| `*` | mark: only `protect`, `retain`, `timeouts` or `retry` changed |
| `/` | forget: the resource leaves steier's state and stays live |
| `>` | move: `renamedFrom` gives the row a new key |
| `<` | adopt: the resource takes over something that exists |

The last line is one of these:

- `N change(s). outputs {...}` when the pass reached the end of the program.
- `cut at <file:line>: <why>. The rest is planned after apply.` at a plain cut.
- `decision at <file:line:col> on a value known after apply (<question>):` at a boolean cut, followed by one indented preview for each answer.

A plan that reads another stack starts with `reads <stack>: <outputs>`. [The reference](reference.md#known-and-pending-values) explains cuts and previews.

With `--json`, `plan` prints:

```json
{
  "plan": {
    "changes": [
      { "key": "slicer.vm.File:env", "action": "update", "at": "steier.js:8", "props": { "...": "..." } }
    ],
    "outputs": { "ip": "192.168.137.2" },
    "complete": true,
    "summary": { "update": 1 }
  },
  "saved": "",
  "diagnostics": []
}
```

The `plan` object has these fields:

| Field | Meaning |
| --- | --- |
| `changes` | One object per change: `key`, `action`, `at`, `props`, and for some actions `options`, `physical`, `to` or `uncompared`. |
| `outputs` | The program's outputs, with `{"$pending": ...}` for a value known only after apply. Present when the pass completed. |
| `complete` | `false` when the pass stopped before the end of the program. |
| `summary` | The number of changes by action, such as `{ "create": 7 }`. |
| `stop` | Where the pass stopped: `{ kind, at, ... }`. `kind` is `boolean`, `plain` or `error`. A boolean stop has `key` and `question`, a plain stop `why`, and an error stop `code`, `message` and `fix`. |
| `previews` | For a boolean stop, one plan object per answer, each with `assume`, the answers it assumes. |
| `pins` | The outputs of other stacks that the plan used, by stack, with a hash of each value. |
| `error` | The message, when the program could not run at all. |

`saved` is the `--out` path, or `""` without `--out`. A plan that fails writes no file, but `saved` still holds the path. `diagnostics` lists every rule the plan broke, previews included, each `{ code, at, message, fix }`.

Exit code 0 means the plan ran, including a plan that stops at a cut. Exit code 1 means the program failed or broke a rule. A rule broken only in a preview leaves the exit code at 0, and `--out` saves the plan. `diagnostics` still lists the rule.

## apply

```text
steier apply [--plan <file>] [--yes] [--stage <name>]
```

Makes what the program declares exist. It takes the stage lock, runs the changes that are ready, saves the state after each one, runs the program again, and repeats until a pass has nothing left to do.

| Flag | Meaning |
| --- | --- |
| `--plan <file>` | Apply only what the saved plan approved. The run fails with `E_PLAN_STALE` if the program, a provider, a provider's pin, the state or another stack's output that the plan used has changed, and with `E_SECRET_ROTATED` if a secret the plan's props take has a new value. Both checks run before any change. |
| `--yes`, `-y` | Do not ask first. |

At a terminal, without `--plan` or `--yes`, `apply` prints the plan and asks `apply these changes? [y/N]`. A plan with no changes that reaches the end of the program exits 0 without asking and without a run, so `apply` saves nothing, not even outputs that changed. `steier apply --yes` saves them. What you approve, at the prompt or with `--plan`, bounds the run. A round whose changes fit no approved preview stops the run as `incomplete`.

`apply` prints each round and each change as it finishes:

```text
round 1: 1 ready, 1 waiting
  +   slicer.vm.VM:web  done
round 2: 1 ready, 0 waiting
  +   slicer.vm.File:env  done
converged in 3 round(s), 81ms. outputs {"ip":"192.168.137.2"}
```

A failed change prints `failed: <error>` on its line. The run then ends with the failure and a `fix:` line for each failed change.

With `--json`, `apply` prints nothing until the run ends, then one object:

| Field | Meaning |
| --- | --- |
| `status` | `converged`, `incomplete`, `aborted` or `failed`. |
| `code` | The error code of a failure with one, such as `E_PLAN_STALE`. |
| `at`, `fix`, `message` | Where the failure is, the next step, and the message. |
| `rounds` | The number of passes. |
| `elapsedNs` | The run's duration in nanoseconds. |
| `outputs` | The program's outputs. |
| `events` | Each step: `{ "kind": "round", round, ready, waiting }`, `{ "kind": "done", round, key, action }` or `{ "kind": "failed", round, key, action, error }`. A forget, move or adopt also has `physical` or `to`. |
| `next` | For `incomplete`, the next plan, in the shape of `plan`'s `plan` object. |
| `diagnostics` | For `failed`, one per failed change, with its `key` and the keys `blocked` by it, or one for the run. |

Exit codes: 0 for `converged`, 1 for `failed` or `aborted`, 3 for `incomplete`.

## destroy

```text
steier destroy [--yes] [--stage <name>]
```

Deletes every resource the stage's state holds, whatever the program now declares, and clears the stage's outputs. It loads each provider from where the state recorded it, so it works after the program stops naming a provider. It takes the stage lock.

| Flag | Meaning |
| --- | --- |
| `--yes`, `-y` | Do not ask first. |

At a terminal, without `--yes`, `destroy` lists the deletions and asks `destroy these N resource(s)? [y/N]`. A retained resource is forgotten, not deleted. A protected resource fails the destroy with `E_PROTECTED`, and a stage that another stack reads with `E_HAS_CONSUMERS`.

The output ends with `destroyed`. `--json` prints the same object as `apply`. The exit codes are those of `apply`.

## refresh

```text
steier refresh [--check] [--write] [--stage <name>]
```

Asks each resource's provider how the resource compares with what is live. It does not run the program, and loads each provider from where the state recorded it.

| Flag | Meaning |
| --- | --- |
| `--check` | Exit 0 when everything is clean, 1 when a read failed, and 2 when something drifted or is gone. |
| `--write` | Record what it found in the state: mark drifted resources, so the next `apply` repairs them, and drop resources that are gone. Takes the stage lock. |

Without `--check`, `refresh` exits 0 whatever it finds. Each resource gets one line:

```text
  ~   slicer.vm.File:env  drift: content sha256 is f6721256852e, state has 4577f77951d6
  =   slicer.vm.VM:web
1 drifted or gone, 0 unreadable. steier refresh --write records it, then steier apply repairs it.
```

| Sign | Health |
| --- | --- |
| `=` | clean |
| `~` | drifted, with what differs |
| `!` | gone |
| `?` | the read failed, with the error |

`--json` prints `{ "rows": [ { "key", "health", "drift", "error" } ], "drifted": <n>, "failed": <n>, "written": <bool> }`. `health` is `clean`, `drifted`, `gone` or `failed`. `drifted` counts drifted and gone resources.

## status

```text
steier status [--stage <name>]
```

Summarizes the stage from its state, without running the program or calling a provider: its resources, its outputs, the stacks it reads and that read it, who holds the stage lock, and what to run next.

```text
project web, stage dev (stages: dev)
2 resource(s)
  slicer.vm.File:env                       gen 2   vm-1:/etc/web.env
  slicer.vm.VM:web                         gen 1   vm-1
outputs {"ip":"192.168.137.2"}
next:
  steier plan shows what the program would change
  steier refresh --check looks for drift
  steier destroy deletes everything in this stage
```

`--json` prints an object with these fields:

| Field | Meaning |
| --- | --- |
| `project`, `stage`, `stages` | The project's name, the stage, and every stage. |
| `resources` | `[ { key, provider, physical, gen, drifted } ]`. `drifted` is left out when false. |
| `outputs` | The outputs of the last converged apply, or `null` when nothing is deployed. |
| `reads` | `[ { path, stage, project, outputs } ]`: the stacks this stage reads. |
| `consumers` | `[ { stack, project, outputs } ]`: the stacks that read this stage. |
| `locked` | Whether a run holds the stage lock now. |
| `lock` | The holder, `{ holder, pid, host, acquired, expires, abort }`, or `null`. |
| `next` | The commands to run next, as text. |

## schema

```text
steier schema [<provider> | <provider>.<service>.<Type> | <provider>.<read> | <provider>.<component>] [--stage <name>]
```

Without an argument, lists each provider the program names, with its source, its pin and what it offers:

```text
slicer  ./providers/slicer, sha256 62aeef6af6bd
  type  slicer.vm.Download
  type  slicer.vm.Exec
  type  slicer.vm.File
  type  slicer.vm.VM
  read  slicer.groups.getGroup
```

A local folder shows the digest of its files as they are now. A remote source shows its pinned commit and digest. `--json` prints `{ "providers": [ { provider, source, commit, sha256, dir, types, reads, components } ] }`.

With an argument, `schema` prints JSON whatever the flags: a provider's whole schema, one type's props and outputs, such as `steier schema slicer.vm.File`, one read's `args` and `result`, or a component's name and file. It loads the program's providers without running the program, so it needs no daemon. A name the program does not offer fails with exit code 1.

## secret

```text
steier secret set <name> [--stage <name>]
```

Stores a secret's value for the stage in `.steier/stages/<stage>/secrets.json`, a file with mode 0600. At a terminal it prompts and reads one line, and the value echoes. Otherwise it reads stdin to the end. It drops one trailing newline either way.

```text
stored secret slicer_token for stage dev. STEIER_SECRET_SLICER_TOKEN overrides it.
```

A name is letters, digits, `_`, `.` and `-`, up to 128 characters, and starts with a letter, a digit or `_`. An empty value fails. `--json` prints `{ "set": "<name>", "stage": "<stage>" }`. See [Stages and secrets](stages-and-secrets.md).

## abort

```text
steier abort [--stage <name>]
```

Asks the run that holds the stage lock to stop once its changes in flight finish. With local state it writes `.steier/stages/<stage>/abort`, so it works only on the machine of the run. With a state store it sets `abort` on the lease, so it works from any machine that shares the store.

```text
asked the run on stage dev to stop once its changes in flight finish
```

With no run holding the lock, `abort` prints `nothing to abort: no run holds the lock on stage dev` and exits 1. `--json` prints `{ "aborting": "<stage>" }`. The stopped run ends with status `aborted`.

## Environment variables

| Variable | Meaning |
| --- | --- |
| `STEIER_SECRET_<NAME>` | The value of the secret `<name>`. `<NAME>` is the name in upper case with each `-` and `.` changed to `_`, so `db-password` reads `STEIER_SECRET_DB_PASSWORD`. It takes precedence over the value `steier secret set` stored, in every stage. |
| `STEIER_CACHE_DIR` | The folder that holds fetched provider folders, under `providers/<digest>/`. The default is `steier` in the user cache directory, such as `~/.cache/steier` on Linux. |
| `GITHUB_TOKEN` | A token that steier sends to the GitHub API as a bearer token. A private repository needs it. steier never sends it with an archive URL. |
| `STEIER_GITHUB_API` | The GitHub REST API's base URL, for GitHub Enterprise. The default is `https://api.github.com`. |
| `STEIER_JOURNAL_DIR` | A directory that receives one ajar journal for each provider or store call, named for the provider's name or the store's folder, and the function, such as `slicer-apply-2979339423.jsonl`. A journal records what the call's sandbox did, and holds no secret values. Leave it unset in normal use. |

Ctrl-C (SIGINT) and SIGTERM cancel the running command. At a `[y/N]` prompt, Ctrl-C does not end the command, which still waits for Enter. An answer other than `y` or `yes` then changes nothing. The answer `y` starts a run that fails on its first provider call or pass.
