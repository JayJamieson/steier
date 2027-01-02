# Provider API

This page is the contract between steier and a provider folder. It lists the files steier reads, what each key of `schema.json` means, the functions `driver.js` exports, and the two modules a driver may import. For the steps to build one, see [Write a provider](providers.md). For components, see [Components](components.md).

## The provider folder

| File | Needed | What it is |
| --- | --- | --- |
| `schema.json` | always | What the provider offers: its name, config, types, reads and the error codes worth a retry. |
| `driver.js` | when the schema has a type or a read | An ES module that creates, updates, refreshes, deletes and reads. |
| `components.js` | no | An ES module whose exports are [components](components.md). |
| other `.js` files | no | Modules that `driver.js` or `components.js` import by a path starting with `./` or `../`. |

steier loads a folder when a program names it in `steier.provider`, or when the state records it for a resource the program no longer declares. A folder with no `schema.json`, a `schema.json` that steier refuses, or types and reads without a `driver.js` fails the load with `E_PROVIDER_LOAD`. So does a folder with no types, no reads and no `components.js`, since it offers nothing. A folder that steier loads only because the state records it fails without a code when it has no `schema.json`, a refused one, or no `driver.js`, so `--json` shows the diagnostic as `E_FAILED`.

The `name` in `schema.json` names the provider, not the folder. One stage uses one source for each name. Two sources that give one name are `E_PROVIDER_VERSION_CONFLICT`.

## schema.json

```json
{
  "name": "notes",
  "config": {
    "url": { "type": "string", "required": true },
    "token": { "type": "string", "secret": true }
  },
  "transient": ["E_RATE_LIMITED"],
  "types": {
    "note.Note": {
      "stateful": false,
      "timeouts": { "create": "2m" },
      "props": {
        "title": { "type": "string", "required": true },
        "body": { "type": "string" }
      },
      "outputs": {
        "id": { "type": "string", "stable": true },
        "title": { "type": "string", "echo": "title" }
      }
    }
  },
  "reads": {
    "note.count": { "args": { "tag": { "type": "string" } }, "result": { "type": "number" } }
  }
}
```

### Top-level keys

| Key | Type | Meaning |
| --- | --- | --- |
| `name` | string | The provider's name. It matches `^[a-z][a-z0-9_]*$` and is the first part of every type, read and resource key: `notes.note.Note`, `notes.note.Note:welcome`. |
| `config` | object of fields | What `steier.provider(source, config)` takes. A provider with no types and no reads cannot have config. |
| `types` | object of types | The resource types, by name. |
| `reads` | object of reads | The reads, by name. |
| `transient` | list of codes | Error codes that a second try may fix. A resource's `retry` option tries again only these and its type's own. Each matches `^E_[A-Z0-9_]+$`. |

Type and read names have two parts, `<service>.<Name>`, because a program calls them as `notes.note.Note(...)` and `notes.note.count(...)`. steier does not check the shape when it loads the schema, and a program cannot call a name of any other shape.

### Types

| Key | Type | Meaning |
| --- | --- | --- |
| `props` | object of fields | What a program declares. |
| `outputs` | object of fields | What `apply` returns and the state records. A program reads them as the resource's attributes. |
| `timeouts` | object | How long a `create`, `update` and `delete` may take, each a duration in whole numbers with units `h`, `m`, `s` or `ms`, such as `"30m"` or `"1h30m"`. Any other key is refused. |
| `transient` | list of codes | Codes this type's calls may pass on a retry, added to the provider's. |
| `stateful` | boolean | The thing holds data that a delete loses, such as a disk. A plan that deletes one and creates one of the same type and props under another key fails with `E_RECREATE_AMBIGUOUS`. |

### Reads

| Key | Type | Meaning |
| --- | --- | --- |
| `args` | object of fields | The object a program passes to the read. |
| `result` | field | Optional. The type of what `read` returns, with `of` and `fields` as on an output. Any part may be `any`. A result that does not fit fails the read with `E_READ`. `null` fits any type, and so does a member left out. |

With `result`, a program can use the fields of a read whose arguments are known only after apply, and a field the result does not declare is `E_NO_SUCH_ATTR`. Without it, the result may be anything, and the plan checks nothing of it until it is known.

### Fields

Each field has a `type` and may have flags.

| Type | Takes |
| --- | --- |
| `string` | A string. |
| `number` | A number. |
| `boolean` | `true` or `false`. |
| `list` | A JSON array. |
| `map` | A JSON object. |
| `object` | A JSON object. |
| `any` | Any JSON value. Only a prop, a config key, a read argument, or a read's `result` or a part of it, may be `any`. |

| Flag | On | Meaning |
| --- | --- | --- |
| `required` | props, config | A declaration that leaves out the prop, or gives it `undefined`, is `E_MISSING_PROP`. A type or read called on an instance whose config lacks the key is `E_PROVIDER_NEEDS_CONFIG`, and the instance's components still work. |
| `replace` | props | A change to the prop deletes the resource and creates it again. |
| `secret` | props, config | The field takes a secret handle and refuses a literal (`E_SECRET_LITERAL`). |
| `secretOk` | props, config | The field may hold a secret handle, alone or joined with text. Any field without `secret` or `secretOk` refuses one (`E_SECRET_LEAK`). |
| `writeOnly` | props | The platform takes the prop and never gives it back, such as a password. `import` leaves it out, and an adoption takes the program's value for it. |
| `echo` | outputs | The output equals the named prop. The plan knows the output before apply when the program gives that prop a value known at plan with no secret handle in it. The prop must exist, must not be `secret`, and must have the output's type, where `map` and `object` count as one. |
| `stable` | outputs | An update leaves the output unchanged, so it stays known while its resource updates. |
| `of` | list fields | The element's field. A program can index a list output that is not known yet, and the plan checks each element a program gives. |
| `fields` | object fields | The members, each a field. A program can read a member of an object output that is not known yet, and reading a member not listed is `E_NO_SUCH_ATTR`. The plan checks each member a program gives, and does not check one the schema leaves out. |

An output is never `any`, and neither is an `of` or a member of `fields`, except inside a read's `result`. The planner reasons on an output's type, as [How steier works](how-it-works.md) explains.

### What steier checks in a schema

steier refuses a schema, with `E_PROVIDER_LOAD`, that has:

- a `name` that does not match `^[a-z][a-z0-9_]*$`,
- a prop, output, config key or read argument with no `type`,
- a field whose `type` is not one of the seven,
- an `any` where the table above does not allow one,
- an `echo` of no prop, of a `secret` prop, or of a prop of another type,
- `writeOnly` on anything but a prop, or `required` on anything but a prop or a config key,
- a `transient` code that does not match `^E_[A-Z0-9_]+$`,
- a timeout that is not a duration, or a `timeouts` key other than `create`, `update` and `delete`,
- config on a provider with no types and no reads,
- a field listed twice in one object.

steier ignores any other key, so a misspelt flag has no effect. It does not check that `apply` returns every output in the schema. A program that reads an output the driver left out gets `undefined`.

At plan, steier checks each declaration against its type. An unknown prop is `E_UNKNOWN_PROP`, and a value known not to fit its field is `E_PROP_TYPE`. [Program API](reference.md) lists every such code.

## driver.js

```js
export async function apply({ op, type, key, tag, project, stage, config, props, prior }) {
	return { physical, outputs }
}
export async function refresh({ type, key, tag, project, stage, prior }) {
	return { exists, drift, outputs }
}
export async function destroy({ type, key, tag, project, stage, prior }) {}
export async function read({ type, project, stage, config, args }) {
	return value
}
async function importThing({ type, key, tag, project, stage, config, physical }) {
	return { physical, props, outputs }
}
export { importThing as import }
```

A driver exports what its schema needs: `apply`, `refresh` and `destroy` for types, and `read` for reads. `import` is optional. A call to a function the driver does not export fails. `delete` and `import` are reserved words in JavaScript, so the delete function is `destroy`, and `import` is exported under that name from a function of another name.

### Inputs

| Field | In | Value |
| --- | --- | --- |
| `type` | every call | The full type or read name, such as `notes.note.Note`. |
| `key` | `apply`, `refresh`, `destroy`, `import` | The resource key, such as `notes.note.Note:welcome`, or `notes.note.Note:launch/index` inside a component. |
| `tag` | `apply`, `refresh`, `destroy`, `import` | `steier=<project>/<stage>/<key>`, the same on every run. |
| `project` | every call | The `name` in the project's `steier.json`. |
| `stage` | every call | The stage, such as `dev`. |
| `op` | `apply` | `"create"` or `"update"`. |
| `config` | `apply`, `read`, `import` | The instance's config as the program gives it now, with secret handles in place. |
| `props` | `apply` | The props as declared, with secret handles in place and every value known. An asset is `{ path, hash }`. |
| `prior` | `apply`, `refresh`, `destroy` | `{ physical, config, props, outputs }` as the state recorded them. `null` for a create. |
| `args` | `read` | The object the program passed. |
| `physical` | `import` | The ID the `adopt` option names. |

`refresh` and `destroy` have no `config` of their own. They use `prior.config`, because the program may no longer declare the resource.

### Results

| Function | Returns |
| --- | --- |
| `apply` | `{ physical, outputs }`. `physical` is the provider's own ID for the thing, such as a hostname, and comes back in `prior.physical`. `outputs` holds every output in the schema. |
| `refresh` | `{ exists, drift, outputs }`. `exists: false`, or no `exists`, means the thing is gone. `drift` is a list of human-readable differences, empty when the thing matches. `outputs` is optional, and steier records it only for a row that drifted, with `refresh --write`. |
| `destroy` | Anything. steier ignores it. |
| `read` | Any JSON value. It must fit the read's `result` when the schema declares one. |
| `import` | `{ physical, props, outputs }`. `physical` is the ID as steier should record it, and defaults to the one asked for. `props` are what a program would declare to make the thing, without `writeOnly` props and without a prop left at the value a program that leaves it out gets. `outputs` are what `apply` would return. |

### When steier calls each function

| Function | Called by | Time limit |
| --- | --- | --- |
| `apply` with `op: "create"` | `apply`, for a resource with no row, and for the create half of a replace | the resource's `timeouts.create`, else the type's, else 20 minutes |
| `apply` with `op: "update"` | `apply`, for a resource whose props, config, secrets or dependencies changed, or that `refresh --write` marked drifted | `timeouts.update`, else the type's, else 20 minutes |
| `destroy` | `apply`, for a resource that left the program and for the delete half of a replace, and `destroy` | `timeouts.delete`, else the type's, else 20 minutes |
| `refresh` | `refresh`, one row at a time | 20 minutes |
| `read` | `plan` and `apply`, once for each distinct read name, config and arguments in a plan, and once in an apply run. An `apply` that asks at a terminal, or that ends `incomplete`, also plans, so it calls each read twice. | 20 minutes |
| `import` | `plan` and `apply`, for a resource with the `adopt` option and no row | 20 minutes |

A replace calls `destroy` and then `apply` with `op: "create"`. `plan` never calls `apply`, `refresh` or `destroy`. Within one round of `apply`, every ready change runs at once, so a driver's calls run concurrently. The deletions of resources that left the program, and those of `destroy`, run one at a time, dependents first. The delete half of a replace runs at the same time as the other changes of its round. A call past its time limit stops where it is and fails with `E_TIMEOUT`, and steier does not try it again.

### Errors

A thrown `Error` fails the call with its message.

- Set `name` to a code that matches `^E_[A-Z0-9_]+$`, such as `E_NOT_FOUND`, and steier reports that code.
- End the message of a coded error with a line `fix: <the next step>`, and steier reports that line as the error's fix in place of the catalog's. A code the catalog does not list gets a fix that points at the message.
- A code in the provider's or the type's `transient` list is tried again when the resource has a `retry` option, waiting 1s, then 2s, doubling up to 30s.
- An error whose `name` is not a code, such as a `TypeError`, is reported as `TypeError: <message>`. An error with no code is `E_FAILED` from `apply` and `destroy`, `E_READ` from `read`, and `E_IMPORT` from `import`.

These codes mean something to steier:

| Code | Throw it from | When |
| --- | --- | --- |
| `E_OWNED` | `apply` | A create finds a thing by the name or ID it would use that this stack did not make. Put the ID that `adopt` takes in the fix line. |
| `E_RESOURCE_GONE` | `apply` | An update, with `prior` set, finds its thing gone. steier does not create it again, because the plan showed an update. `steier refresh --write` drops the row and the next plan creates it. |
| `E_NOT_FOUND` | `import`, `read` | There is no such thing. |
| `E_NO_IMPORT` | `import` | The type cannot be adopted. A driver with no `import` export gets this code for every type. |

### The sandbox

Each call runs in a new ajar sandbox that steier closes before the call returns, so a driver keeps nothing between calls. The sandbox has:

- ajar's core platform: `console`, timers, `TextEncoder`, `TextDecoder`, `atob`, `btoa`, `structuredClone`, `performance.now`, `crypto.getRandomValues`, `crypto.randomUUID` and `URL`,
- `steier:http` and `steier:fs`,
- the modules of the provider's folder, by a path starting with `./` or `../`.

It has no other network or file access, and no Node or npm modules. `console.log`, `console.info`, `console.warn` and `console.error` write log lines to steier's standard error. `console.debug` writes nothing.

With `STEIER_JOURNAL_DIR` set to a directory, each call writes an ajar journal there, named `<provider>-<function>-<random>.jsonl`, of everything that crossed into and out of the sandbox.

## Secret handles

A program passes a secret as a handle, and config and props reach the driver with the handles in place:

```json
{ "$secret": "secret:notes_token" }
{ "$join": ["Bearer ", { "$secret": "secret:notes_token" }] }
```

A handle from `steier.secret` is the first form. A template string that joins a handle with text is the second. The driver passes handles on to `steier:http`, which resolves them in Go when it sends the request, so a secret's value never enters the driver's JavaScript, the state or a journal. Build a header from a config handle with `$join`:

```js
const headers = { Authorization: { $join: ["Bearer ", config.token] } }
```

Everything `steier:http` and `steier:fs` return has each secret value steier knows replaced with `***`.

## steier:http

```js
import { request } from "steier:http"

const { status, headers, body } = await request({
	method: "POST",
	url: "https://api.example/v1/things",
	query: { tag, ids: ["a", "b"] },
	headers: { Authorization: { $join: ["Bearer ", config.token] } },
	body: { name: "web" },
	response: "json",
	timeout: 60_000,
})
```

| Field | Default | Meaning |
| --- | --- | --- |
| `method` | `"GET"` | The HTTP method. |
| `url` | none | The URL. A handle or `$join` is allowed. |
| `socket` | none | A unix socket to dial instead of the URL's host. A relative path is from the project directory. |
| `query` | none | Query parameters, each a string or a list of strings. Each replaces a parameter of the same name in `url`. A handle or `$join` is allowed in each. |
| `headers` | none | Request headers. A handle or `$join` is allowed in each value. |
| `body` | none | The request body, in one of the forms below. |
| `response` | by content type | How to read the response body, as below. |
| `timeout` | 10 minutes | The request's time limit, in milliseconds. |

`body` is one of:

| Value | Sent as |
| --- | --- |
| absent or `null` | no body |
| a string, a handle or a `$join` | the text, `text/plain; charset=utf-8` |
| `{ file: "path" }` | the project file's bytes, `application/octet-stream` |
| `{ base64: "..." }` | the decoded bytes, `application/octet-stream` |
| `{ tar: "path" }` or `{ tar: "path", gzip: true }` | the project folder's files as a tar stream, `application/x-tar`, or gzipped, `application/gzip` |
| any other JSON value | the value with every handle in it resolved, `application/json` |

A tar stream holds the files `fs.list` names, at their paths from the folder, with the folders above them. Each file keeps its permission bits, and no entry has a time or an owner, so one folder always makes the same stream. A `Content-Type` in `headers` replaces the one the body sets.

`response` is one of:

| Value | `body` in the result |
| --- | --- |
| absent | parsed JSON when the response's `Content-Type` contains `json`, otherwise the text |
| `"json"` | parsed JSON, or the text when it does not parse |
| `"text"` | the text |
| `"bytes"` | the bytes, base64-encoded |
| `{ file: "path" }` | A 2xx body is written to the project file, creating its folders, and `body` is `{ file, bytes, sha256 }`. Any other status gives the text. |

The result's `status` is the HTTP status. A 404 or a 500 does not throw, so check it. `headers` has lowercase names, and a header sent more than once is one value joined with `, `. Secret values are replaced with `***` in the headers, the text, every key and string of parsed JSON, and the bytes, but not in a body written to a file.

A request that cannot be sent throws an error with code `E_HTTP`: a refused connection, a timeout, a bad URL, a missing secret, or a `file` or `tar` path outside the project. Each request uses its own connection and closes it, so nothing outlives the call. A request over TCP follows redirects and uses `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY` from the environment. A request over a socket uses no proxy.

## steier:fs

```js
import * as fs from "steier:fs"

await fs.sha256("out/page.html")
await fs.list("site")
await fs.stat("out/page.html")
```

| Function | Returns |
| --- | --- |
| `sha256(path)` | A file's SHA-256 in hex, or a folder's hash as `steier.asset` makes it. |
| `list(path)` | A folder's files at any depth, `[{ path, size }]`, each `path` from the folder, in byte order of the paths. |
| `stat(path)` | `{ exists, size, isDir }`, or `{ exists: false, size: 0, isDir: false }` when nothing is there. |

Paths are from the project directory, use `/`, and must stay inside the project. A path that leaves it throws `E_PATH`. Every read goes through the project directory as a root, so a symlink cannot lead out of it either. Other failures throw `E_FS`. File names and error messages pass through the secret redactor. A driver writes files only through `request` with `response: { file }`.

### Assets

A prop that takes `steier.asset(path)` gets `{ path, hash }`, with `path` as the program wrote it. `hash` changes whenever the content does, so a changed asset is an update and a driver need not compare files itself.

An asset is a file or a folder, and `fs.stat(path).isDir` tells which. Send a file with `body: { file: path }`. Send a folder's files one at a time with ``body: { file: `${path}/${f.path}` }`` for each `f` of `fs.list(path)`, or all at once with `body: { tar: path }`.

A folder's hash is the SHA-256 of one line per file, in the order `fs.list` gives: the path, a NUL byte, the file's SHA-256 in hex and a newline. An empty folder inside it adds nothing, and `fs.sha256(path)` gives the same hash. A symlink in the folder counts as the file it points to. A symlink that leads out of the project, to a folder or to nothing is `E_ASSET` at plan.
