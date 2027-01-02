# Slicer provider

The Slicer provider manages SlicerVM microVMs through the Slicer daemon's REST API. It has four types, `slicer.vm.VM`, `slicer.vm.File`, `slicer.vm.Exec` and `slicer.vm.Download`, and one read, `slicer.groups.getGroup`. It is the folder `providers/slicer` in the steier repository, a `schema.json` and a `driver.js`.

```js
const slicer = steier.provider("github.com/JayJamieson/steier/providers/slicer@main", {
	url: "/var/run/slicer/slicer.sock",
	token: steier.secret("slicer_token"),
	group: "vm",
})

const web = slicer.vm.VM("web", { cpus: 1, ramGb: 2 })
slicer.vm.File("env", { vm: web.hostname, path: "/etc/web.env", content: `IP=${web.ip}\n` })
```

A program may name a copy of the folder in the project instead, such as `"./providers/slicer"`.

## Config

| Key | Type | Flags | Meaning |
| --- | --- | --- | --- |
| `url` | string | | The daemon's unix socket path, starting with `/` or `./`, or its `http://` or `https://` URL. A `./` path is from the project directory. |
| `token` | string | `secret` | The daemon's API token, sent as `Authorization: Bearer <token>`. Without it, requests carry no `Authorization` header. |
| `group` | string | | The host group a VM goes in when its `group` prop is left out. |

The schema does not mark `url` as required, so a program without it plans. The first call to the daemon then fails with `E_SLICER_CONFIG`.

Set the token with `steier secret set slicer_token < ~/.slicer/token`, or in `STEIER_SECRET_SLICER_TOKEN`. The token is a credential, so a new value changes no resource.

Changing `url` or `group` changes every Slicer resource the instance declares to an update. Each VM records its outputs again and stays in the group it was made in. Each File is written again, each Exec runs again and each Download copies again.

## `slicer.vm.VM`

A microVM in a host group. The type is `stateful`, so a plan that deletes one VM and creates one with the same props under another key fails with `E_RECREATE_AMBIGUOUS`. Use `renamedFrom` to rename one.

### Props

| Prop | Type | Flags | Meaning |
| --- | --- | --- | --- |
| `group` | string | `replace` | The host group. Left out, the VM goes in the config's `group`, or in the daemon's only group. With neither and more than one group, a create fails with `E_SLICER_CONFIG`, naming the groups. |
| `cpus` | number | `replace`, `writeOnly` | The number of vCPUs. Left out or `0`, the daemon decides. |
| `ramGb` | number | `replace`, `writeOnly` | The RAM in GiB. Left out or `0`, the daemon decides. |
| `tags` | list | `replace` | Tags to add to the VM. steier adds its own, `steier=<project>/<stage>/<key>`. |
| `userdata` | string | `replace`, `writeOnly` | The VM's userdata. A create with userdata waits for it to finish. |

### Outputs

| Output | Type | Flags | Meaning |
| --- | --- | --- | --- |
| `hostname` | string | | The VM's hostname. It is also the row's physical ID. |
| `ip` | string | | The VM's IP address, without a prefix length. |
| `group` | string | | The host group the VM is in. |

### Behaviour

- **Create.** The driver first looks for a VM that carries the resource's tag, so a run that crashed after a create finds the VM it made. Otherwise it creates a persistent VM with the tags and the props given, and waits for the VM's agent to answer, or for its userdata to finish, for up to 10 minutes.
- **Update.** Every prop replaces the VM, so an update comes only from a change of config, a `refresh --write` that found drift, or a dependency that was created again. It finds the VM and records its outputs, and changes nothing on the VM. An update whose VM is gone fails with `E_RESOURCE_GONE`. If Slicer gave the VM's hostname to a VM another resource of the stage made, the update fails with `E_OWNED`. In both cases, `steier refresh --write` drops the row, and the next plan creates the VM.
- **Delete.** The driver deletes the VM from its group. A VM that is already gone counts as deleted.
- **Refresh.** The driver finds the VM by its tag, or by its hostname when no resource of the stage tagged it, as after an adoption. With no such VM, the row is gone. A VM whose IP address changed has drifted, and `refresh --write` records its new outputs.
- **Adopt.** `adopt` takes a hostname. The driver reports the VM's `group` when it is not the group a VM gets without the prop, and its tags without steier's own. The daemon does not report `cpus`, `ramGb` or `userdata`, so an adoption takes the program's values for them. An adopted VM does not get steier's tag. A hostname with no VM is `E_NOT_FOUND`.

## `slicer.vm.File`

A file on a VM, written from text or from a file or folder of the project.

### Props

| Prop | Type | Flags | Meaning |
| --- | --- | --- | --- |
| `vm` | string | `required`, `replace` | The VM's hostname, usually a VM's `hostname` output. |
| `path` | string | `required`, `replace` | The absolute path of the file on the VM, or of the folder to unpack into. |
| `content` | string | `secretOk` | The file's text. It may hold a secret handle. |
| `source` | object | | An asset, `steier.asset(path)`, of a file or a folder of the project. When both are given, `source` wins over `content`. |
| `mode` | string | | The file's permission bits, such as `"0600"`. Left out, `"0644"`. A folder `source` with `mode` is `E_SLICER_FILE`. |
| `uid` | number | | The owner's user ID. The group ID is the same number. Left out, `0`. |

### Outputs

| Output | Type | Flags | Meaning |
| --- | --- | --- | --- |
| `path` | string | `echo` | The `path` prop, known at plan. |
| `sha256` | string | | The SHA-256 of the file as written, made on the VM. For a folder, the folder's asset hash, made on the VM from the files it copied. |
| `files` | list of string | | A folder's files, by their paths from the folder. A File of one file does not set it. |

### Behaviour

- **Create and update.** The driver writes `content`, or the `source` file, to `path` through the daemon's copy API, with the owner and mode the props give, and then hashes the file on the VM. With neither `content` nor `source`, the file is empty. A folder `source` is sent as one tar stream and unpacked under `path`, as `slicer cp -r` does, and each file keeps its permission bits. An update of a folder deletes the files that have left it.
- **Update on a gone VM.** An update whose `vm` is unchanged and gone fails with `E_RESOURCE_GONE`.
- **Delete.** The driver deletes the file, or each file of a folder, and leaves the folders they were in. A missing VM or a missing file counts as deleted.
- **Refresh.** A missing VM or a missing `path` makes the row gone. A hash that differs from `sha256` is drift. For a folder, only the files in `files` count, so a file in `path` that steier did not copy is not drift, and a missing one is.
- **Adopt.** Not supported (`E_NO_IMPORT`).

## `slicer.vm.Exec`

A command run on a VM.

### Props

| Prop | Type | Flags | Meaning |
| --- | --- | --- | --- |
| `vm` | string | `required` | The VM's hostname. |
| `run` | string | `required`, `secretOk` | The command, run by `/bin/bash`. |
| `uid` | number | | The user ID to run as. The group ID is the same number. Left out, `0`. |
| `cwd` | string | | The working directory. |
| `env` | map | `secretOk` | Environment variables, each a string that may hold a secret handle. |
| `triggers` | list | | Values whose change runs the command again, such as another resource's `sha256`. The driver does not read them. |
| `allowFailure` | boolean | | `true` records a non-zero exit status instead of failing. |
| `destroy` | string | | A command to run when the resource is deleted. |

### Outputs

| Output | Type | Flags | Meaning |
| --- | --- | --- | --- |
| `exitCode` | number | | The command's exit status. |
| `stdout` | string | | What the command wrote to standard output, with each secret value replaced with `***`. |

### Behaviour

- **Create and update.** The driver runs `run` on the VM and waits for it to finish. No prop replaces an Exec, so a change of any prop, a dependency created again, or a rotated secret that `run` or `env` takes runs the command again. A change of `vm` runs it on the new VM and does not run `destroy` on the old one.
- **Failure.** A non-zero exit status fails the change with `E_EXEC_FAILED` and the last 800 characters of standard error, or of standard output when standard error is empty. With `allowFailure: true`, the change succeeds and `exitCode` holds the status. Standard error is not recorded.
- **Update on a gone VM.** An update whose `vm` is unchanged and gone fails with `E_RESOURCE_GONE`.
- **Delete.** If `destroy` is set and the VM exists, the driver runs it as `uid`, without `env` or `cwd`. Its exit status is not checked.
- **Refresh.** The row exists while its VM does. An Exec never drifts.
- **Adopt.** Not supported (`E_NO_IMPORT`).

## `slicer.vm.Download`

A file copied from a VM into the project.

### Props

| Prop | Type | Flags | Meaning |
| --- | --- | --- | --- |
| `vm` | string | `required` | The VM's hostname. |
| `path` | string | `required` | The file's path on the VM. |
| `dest` | string | `required` | Where to write it, from the project directory. A path outside the project fails the change with `E_HTTP`. |
| `triggers` | list | | Values whose change copies the file again. The driver does not read them. |

### Outputs

| Output | Type | Flags | Meaning |
| --- | --- | --- | --- |
| `dest` | string | `echo` | The `dest` prop, known at plan. |
| `sha256` | string | | The SHA-256 of the file written. |
| `bytes` | number | | The file's size in bytes. |

### Behaviour

- **Create and update.** The driver copies `path` from the VM to `dest`, making the folders above `dest`. A change of any prop copies it again.
- **Update on a gone VM.** An update whose `vm` is unchanged and gone fails with `E_RESOURCE_GONE`.
- **Delete.** Nothing happens. The file stays in the project.
- **Refresh.** The row exists while its VM does. The driver does not look at `dest`, so a Download never drifts.
- **Adopt.** Not supported (`E_NO_IMPORT`).

## `slicer.groups.getGroup`

A read of one host group, such as `slicer.groups.getGroup({ name: "vm" })`.

### Arguments

| Argument | Type | Flags | Meaning |
| --- | --- | --- | --- |
| `name` | string | | The host group's name. |

### Result

| Field | Type | Flags | Meaning |
| --- | --- | --- | --- |
| `name` | string | | The group's name. |
| `cpus` | number | | The `cpus` the daemon reports for the group. |
| `ramGb` | number | | The `ram_bytes` the daemon reports for the group, in whole GiB, rounded down. |
| `count` | number | | The `count` the daemon reports for the group. |

A name with no group fails the read with `E_NOT_FOUND`, and the message lists the groups there are.

## Errors

| Code | Thrown by | When |
| --- | --- | --- |
| `E_SLICER_CONFIG` | every call | The config has no `url`, or a VM create has no group and the daemon has more than one. |
| `E_SLICER_API` | every call | The daemon answered with an error, such as 401 for a wrong token, or an Exec's output was not text. |
| `E_EXEC_FAILED` | `slicer.vm.Exec` | The command exited with a status other than 0 and `allowFailure` is not `true`. |
| `E_SLICER_FILE` | `slicer.vm.File` | `mode` is set and `source` is a folder. |
| `E_RESOURCE_GONE` | File, Exec, Download and VM updates | The VM is gone. |
| `E_OWNED` | VM updates | Slicer gave the VM's hostname to a VM another resource of the stage made. |
| `E_NOT_FOUND` | `adopt` of a VM, `getGroup` | No VM has the hostname, or no group has the name. |
| `E_NO_IMPORT` | `adopt` of a File, Exec or Download | Only a VM can be adopted. |
| `E_HTTP` | every call | steier could not reach the daemon, or a Download's `dest` is outside the project. |

## Limits

- The schema sets no `timeouts` and no `transient` codes. Each call has 20 minutes unless the resource's `timeouts` option says otherwise, and the `retry` option never tries a Slicer call again.
- Each request to the daemon also has its own limit: 11 minutes for a VM create, and 10 minutes for every other request, such as the one that runs an Exec's command. A request past its limit fails the call with `E_HTTP`, and a `timeouts` option longer than the limit does not change that. An Exec whose command runs longer than 10 minutes fails.
- Every VM prop replaces the VM. There is no way to resize a VM in place.
- `cpus`, `ramGb` and `userdata` are not read back, so a change to them outside steier is not drift.
- Only a VM can be adopted. `adopt` finds a VM by hostname alone, so it also finds a VM another stack or stage made.
- Slicer reuses hostnames, so a VM deleted outside steier may have its hostname given to a new VM. `refresh` and a VM update look for the VM's tag first. When no VM has the tag, they take the VM at the recorded hostname, unless another resource of the same stage tagged it. So a VM made by hand, or by another stage or project, at that hostname counts as the deleted VM, and `refresh` reports it clean.
- A VM delete checks no tag. `steier destroy`, a VM that leaves the program, and the delete half of a VM replace delete the VM that has the recorded hostname now, whoever made it. That includes a VM another resource of the same stage made, even after `refresh` reported the row gone. After a VM is deleted outside steier, run `steier refresh --write` before any of these, and check which VM now has the hostname. `refresh --write` drops the row when no VM has the hostname, or when another resource of the stage tagged the VM that has it. It keeps the row for any other VM.
- An Exec never drifts, and a Download does not check the file it wrote.
