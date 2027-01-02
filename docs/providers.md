# Writing a provider

A provider is a folder with two files, and may have a third:

```text
providers/notes/
  schema.json     what the provider offers: its name, config, types and reads
  driver.js       an ES module that does the work
  components.js   optional: an ES module whose exports are components (see Components)
```

A program loads it by its source, here a folder of the project:

```js
const notes = steier.provider("./providers/notes", { url: "https://notes.example", token: steier.secret("notes_token") })
notes.note.Note("welcome", { title: "Welcome", body: "hello" })
```

The path is relative to the file that calls `steier.provider`, and starts with `./` or `../`. steier reads every source before it runs the program, opens each folder once, and names the provider by the `name` in its `schema.json`. A folder of the project is whatever is in it, with no pin. A saved plan records a digest of every file in the folder, `components.js` included, so `apply --plan` refuses the plan if a provider changed since (`E_PLAN_STALE`).

A provider can also come from a folder of a GitHub repository at a ref, or from an https archive. `steier lock` pins each such source in `steier.lock`, and `docs/reference.md` lists the forms. The state records where each provider came from, with its pin, so `destroy` and `refresh` still reach a provider the program no longer names. Keep a local folder until its resources are gone. A remote one is fetched again by the pin the state recorded.

`docs/example-provider/notes` is a complete provider for a small notes API, and `TestExampleProvider` in `cmd/steier/e2e_test.go` applies it against a test server. `providers/slicer` is a larger one.

## Publishing a provider

- In a repository, a provider is any folder with `schema.json`: `github.com/acme/infra/providers/notes@v1` is `providers/notes` at the tag `v1`. Tag releases, so programs pin a tag and move to the next with `steier lock --update`.
- As an archive, pack the folder as a gzipped tar, with `schema.json` at its root or in the one folder at its root: `tar czf notes-1.0.tgz notes`. Serve it over https, and do not change what a URL serves: a pinned URL that serves other files fails with `E_LOCK_MISMATCH`.
- A fetched folder holds files, folders and symlinks that stay inside it. steier refuses an archive with an absolute path, a `..` part, a symlink out of the folder, a hard link or a device, a download over 100 MiB, or a provider folder over 64 MiB.
- The pin's digest covers each file's path and bytes and each symlink's target. A folder of the project and the same files fetched have one digest, which `steier schema` shows.

## schema.json

```json
{
  "name": "notes",
  "config": {
    "url": { "type": "string" },
    "token": { "type": "string", "secret": true }
  },
  "types": {
    "note.Note": {
      "props": {
        "title": { "type": "string" },
        "body": { "type": "string" }
      },
      "outputs": {
        "id": { "type": "string", "stable": true },
        "title": { "type": "string", "echo": "title" }
      }
    }
  },
  "reads": {
    "note.count": { "result": { "type": "number" } }
  }
}
```

- `name` matches `^[a-z][a-z0-9_]*$`. It is the first part of every type, read and resource key: `notes.note.Note`, `notes.note.Note:welcome`.
- Type and read names have two parts, `<service>.<Name>`, because a program reaches them as `notes.note.Note(...)`.
- Each field has a `type`: `string`, `number`, `boolean`, `list`, `map` or `object`, and so does an `of` or a member of `fields`. A prop, config key or read argument may also be `any`, which takes any JSON value, such as a policy given as text or as an object. An output cannot, because the planner reasons on an output's type. steier refuses a schema with any other type. A plan checks each prop a program gives against it and fails with `E_PROP_TYPE` when the value is known not to fit: a literal of another type, text joined around a value known only after apply, or an output whose own schema type is another. It checks each element of a list whose field has an `of`, and each member of an object whose field has `fields`, as far as the program gives them, and the message names the path, such as `tags[1]` or `config.port`. A member `fields` does not name is not checked. `map` and `object` both take a JSON object. A value known only after apply whose type the plan does not know, such as a read's result, fits any prop, and so does a secret handle, whose value no VM sees.
- A read may declare its `result`, the type of what `read` returns, as an output's: a `type`, with `of` for a list and `fields` for an object, such as `{ "type": "object", "fields": { "name": { "type": "string" }, "tags": { "type": "list", "of": { "type": "string" } } } }`. Any part of it may be `any`. While a read waits on a value known only after apply, its result is pending, and the plan knows its type and each field's, as it knows an output's: a field the result does not declare is `E_NO_SUCH_ATTR`, and so is one a known result neither declares nor has, and a field of another type than a prop takes is `E_PROP_TYPE`. A result that does not fit its `result` fails the read with `E_READ`. `null` fits any type, as does a member left out, since a read may find nothing. A read without `result` may return anything, and the plan checks nothing of it until it is known.
- `"transient": ["E_RATE_LIMITED", "E_BUSY"]`, at the top or on a type, lists the error codes a call may pass if it is tried again. A resource's `retry` option tries again only these, the provider's and its type's. List only errors a second try can fix, and throw them as the section on `driver.js` says.
- `"stateful": true` on a type says its thing holds data that a delete loses, such as a database or a VM's disk. A plan that deletes one and creates one of the same type and props under another key, a rename without `renamedFrom`, fails with `E_RECREATE_AMBIGUOUS`.
- A type may give `"timeouts": { "create": "30m", "update": "5m", "delete": "10m" }`, how long each operation may take, in whole numbers with units `h`, `m`, `s` or `ms`. A resource's `timeouts` option goes over it. Without either, a call has 20 minutes.

The flags on a field are:

| Flag | On | Meaning |
| --- | --- | --- |
| `replace` | props | A change to this prop deletes the resource and creates it again. |
| `secret` | props, config | The field takes a secret handle and refuses a literal (`E_SECRET_LITERAL`). |
| `secretOk` | props, config | The field may hold a secret handle, alone or joined with text. Any other field refuses one (`E_SECRET_LEAK`). |
| `required` | config, props | A type or read of an instance whose config lacks the field is `E_PROVIDER_NEEDS_CONFIG`. The instance's components work without it. A declaration that leaves out the prop, or gives it `undefined`, is `E_MISSING_PROP`. |
| `writeOnly` | props | The platform takes the prop and never gives it back, as a password. An adoption takes the program's value for it, and `import` leaves it out. |
| `echo` | outputs | The output equals the named prop, which has the output's type and is not `secret`. The planner knows the output before apply when the program gives the prop a value known at plan with no secret handle in it, such as a list of strings. |
| `stable` | outputs | An update leaves the output unchanged, so it stays known while its resource updates. |
| `of` | list outputs and props, a read's `result` | The element's field, so a program can index a list that is not known yet, and a plan checks each element a program gives. |
| `fields` | object outputs and props, a read's `result` | The members, so a program can read a member of an object that is not known yet, and a plan checks each member a program gives. A member it does not list is `E_NO_SUCH_ATTR` when read from a pending value. |

Outputs that are neither `echo` nor known from the state are pending until apply, and the planner treats them as described in `docs/how-it-works.md`.

## driver.js

The driver exports four async functions, and may export a fifth, `import`. Each takes one object:

```js
export async function apply({ op, type, key, tag, project, stage, config, props, prior }) {
  return { physical, outputs }
}
export async function refresh({ type, key, tag, project, stage, prior }) {
  return { exists, drift, outputs }
}
export async function destroy({ type, key, tag, project, stage, prior }) {}
export async function read({ type, project, stage, config, args }) {
  return anyJSONValue              // of the read's result type, when the schema declares one
}
async function importThing({ type, key, tag, project, stage, config, physical }) {
  return { physical, props, outputs }
}
export { importThing as import }   // import is reserved, so export it by this name
```

- `type` is the full type name, such as `notes.note.Note`, and `key` the resource key.
- `op` is `"create"` or `"update"`. A replace is a `destroy` followed by an `apply` with `"create"`.
- `prior` is `{ physical, config, props, outputs }` as the state recorded it, and `null` for a create. `refresh` and `destroy` get the config from `prior.config`, because the program may no longer declare the resource.
- `physical` is the provider's own ID for the thing, such as a hostname. steier stores it and passes it back in `prior`.
- `outputs` must hold every output in the schema.
- `refresh` returns `exists: false` when the thing is gone. `drift` is a list of human-readable differences, empty when the thing matches. `refresh --write` records a drifted row's returned `outputs` and marks it, so the next apply updates it.
- `destroy` is named for JavaScript, where `delete` is reserved.
- `import` is optional, and is what the `adopt` option uses. It changes nothing and reports what is live under `physical`: `physical` as steier should record it, `props` as a program would declare them to make that thing, leaving out `writeOnly` props and any prop left at what a program that leaves it out gets, and `outputs` as `apply` would return them. Throw `E_NOT_FOUND` when there is no such thing, and `E_NO_IMPORT` for a type that cannot be adopted. A driver with no `import` cannot adopt anything (`E_NO_IMPORT`). It runs during plan, and again at apply.
- A thrown `Error` fails the call with its message. Set its `name` to an `E_` code, such as `E_NOT_FOUND`, and steier reports that code. A code the schema lists as `transient` is tried again when the resource has a `retry` option. A coded error may end its message with a line `fix: <the next step>`, such as `fix: adopt it with { adopt: "vm-3" }`, and steier reports it as the error's fix in place of the code's own.
- Two codes say that what is live contradicts what steier recorded. `apply` throws `E_OWNED` when a create finds a thing it would make, by its name or ID, that this stack did not make, with the fix naming the ID `adopt` takes. It throws `E_RESOURCE_GONE` when an update, with `prior` set, finds its thing gone. steier does not create it again on its own, because the plan showed an update: `steier refresh --write` drops the row, and the next plan creates it.

The driver may import other modules in its folder and nothing outside it. Each call runs in a new ajar sandbox that is closed before the call returns, so a driver keeps no state between calls. The sandbox has ajar's core platform (`console`, `URL`, `TextEncoder`, timers, `crypto.getRandomValues` and the like), `steier:http` and `steier:fs`. It has no other network or file access. A call may run for up to 20 minutes, or for the type's timeout or the resource's `timeouts` option when one is set. A call past it stops, wherever it is, and fails with `E_TIMEOUT`.

## Components

A component is a function that declares a group of resources. A provider ships its components in `components.js`, and a program calls them on an instance of the provider, as it calls a type:

```js
// providers/notes/components.js
import { listOf } from "./lib/list.js"

export function Thread(id, { title, posts }, notes) {
  const ids = posts.map((body, n) => notes.note.Note(`post-${n + 1}`, { title: `${title} ${n + 1}`, body }).id)
  return notes.note.Note("index", { title, body: listOf(ids) }).id
}
```

```js
// steier.js
const notes = steier.provider("./providers/notes", { url: "https://notes.example", token: steier.secret("notes_token") })
export const launch = notes.Thread("launch", { title: "Launch", posts: ["plan", "go"] })
```

- Every export of `components.js` is a component, named by its export name, and must be a function. `export * from` counts. A default export, an export named `then` or one named like a service of the provider's types and reads, such as `note` here, is `E_PROVIDER_LOAD`: `notes.note` would be ambiguous.
- A component takes the ID first, one object of arguments second, and the instance it was called on third. steier runs it as `steier.component(id, ...)` runs its function, so every key it declares starts with `<id>/`: `notes.note.Note:launch/index`. What it returns is what the call returns.
- The third argument lets a component declare its own provider's types, reads and other components, with the caller's config. Everything else comes in the arguments, other providers' instances included: a component loads no provider, and `steier.provider` in `components.js` or a module it imports is `E_PROVIDER_SOURCE`. It reads no other stack either: `steier.outputs` there is `E_PROGRAM`, because its path would resolve against whichever project calls the component. The caller passes what it read in the arguments.
- Each instance of the provider has the components, and two providers may each have a component of one name, since each hangs off its own instances.
- `components.js` may import the folder's other modules by a path starting with `./` or `../`, and nothing outside the folder, with import declarations only. Anything else is `E_IMPORT`.

A component is program code, not driver code. steier rewrites `components.js` and what it imports as it rewrites the program's files, and runs them in the plan sandbox with the program. The program's rules hold inside a component: a pending value flows through it, a decision on one is a cut, a secret handle goes only to `secret` and `secretOk` fields, and the clock and `Math.random` are refused. A component has no `steier:http` or `steier:fs`, and no driver runs it. An error inside one names its file and line in the provider folder: `providers/notes/components.js:13` for a folder of the project, `github.com/acme/infra/notes@v1/components.js:13` for a fetched one.

A provider may offer only components: a `schema.json` with a name and nothing else, a `components.js`, and no `driver.js`. A program loads it with its source alone, `steier.provider("./providers/blog")`, and config for it is `E_PROVIDER_NO_CONFIG`. Its components declare the types of the instances the caller passes them.

## Idempotency

steier may run any call again after a crash or an interrupted run, so write each one to be safe to repeat.

- **Adopt by tag.** `tag` is `steier=<project>/<stage>/<key>` and is the same on every run. Attach it to what you create, and on a create look for a thing that already has it before making a new one. A run that died after creating a thing but before saving the state then finds it instead of making a second.
- **A delete of something already gone succeeds.** Treat 404 as done.
- **Find an adopted thing by its physical ID.** An adopted thing does not carry the tag, so `refresh` and an update look it up by `prior.physical`.
- **Observe before undoing.** If undoing needs something that may be gone, such as running a command on a VM that was deleted, check first and do nothing when it is.

## Secrets

A program passes a secret as a handle, `{ "$secret": "secret:<name>" }`, or joins one with text as `{ "$join": ["Bearer ", { "$secret": "secret:<name>" }] }`. Config and props reach the driver with handles in place, and the driver passes them on to `steier:http`, which resolves them in Go at the moment it sends the request. A secret's value never enters the driver's JavaScript, the state file or a journal. Everything steier returns to the driver has every secret value steier knows replaced with `***`.

Build a header from a handle with `$join`:

```js
const auth = { Authorization: { $join: ["Bearer ", config.token] } }
```

## steier:http

```js
import { request } from "steier:http"

const { status, headers, body } = await request({
  method: "POST",                // default "GET"
  url: "https://api.example/v1/things",
  socket: "/run/daemon.sock",    // optional: dial this unix socket; the URL's host is then ignored
  query: { tag, ids: ["a", "b"] },
  headers: { Authorization: { $join: ["Bearer ", config.token] } },
  body: { name: "web" },
  response: "json",
  timeout: 60_000,               // milliseconds, default 10 minutes
})
```

Any string in `url`, `query` values, `headers` values and `body` may be a secret handle or a `$join`, resolved in Go at send time. A relative `socket` path is relative to the project directory.

`body` is one of:

| Value | Sent as |
| --- | --- |
| absent or `null` | no body |
| a string, a handle or a `$join` | `text/plain; charset=utf-8` |
| `{ file: "path" }` | the project file's bytes, `application/octet-stream` |
| `{ base64: "..." }` | the decoded bytes, `application/octet-stream` |
| `{ tar: "path" }`, with `gzip: true` or not | the project folder's files as a tar stream, `application/x-tar`, or gzipped, `application/gzip`. It holds the files `fs.list` names, at their paths from the folder, with the folders above them, each file with its permission bits and none with a time or an owner, so a folder always makes the same stream |
| any other JSON value | `application/json`, with every handle in it resolved |

`response` is one of:

| Value | `body` in the result |
| --- | --- |
| absent | parsed JSON when the response's content type contains `json`, otherwise text |
| `"json"` | parsed JSON, or the text when it does not parse |
| `"text"` | the text |
| `"bytes"` | the bytes, base64-encoded |
| `{ file: "path" }` | a 2xx body is written to the project file, and `body` is `{ file, bytes, sha256 }`. Any other status gives the text. |

Every status comes back in `status`, so check it: a 404 or a 500 does not throw. A failure to send, such as a refused connection, a timeout or a path outside the project, throws a `HostError` with code `E_HTTP`. Header names in `headers` are lowercase. Secret values are replaced with `***` in the headers, the text, every string in parsed JSON, and the decoded bytes, but not in a body written to a file.

`Content-Type` follows the body, and a `Content-Type` in `headers` overrides it. Each request uses its own connection, so nothing outlives the driver call.

## steier:fs

```js
import * as fs from "steier:fs"

await fs.sha256("out/page.html")  // the file's SHA-256, in hex, or a folder's hash as steier.asset makes it
await fs.list("site")             // a folder's files, at any depth: [{ path: "css/a.css", size: 3 }, ...]
await fs.stat("out/page.html")    // { exists, size, isDir }, or { exists: false }
```

Paths are relative to the project directory and must stay inside it. Every function of `steier:fs` and `steier:http` keeps to it through a symlink too, reading and writing, and what `steier:fs` returns, a listed file name or an error, passes through the secret redactor. Other failures throw a `HostError` with code `E_FS`. Drivers write files only through `request`'s `response: { file }`.

### Assets

A prop that takes `steier.asset(path)` gets `{ path, hash }`, with `path` as the program wrote it, from the project directory. `hash` changes whenever the content does, so a changed asset is an update and the driver need not compare files itself.

An asset may be a file or a folder, and `fs.stat(path).isDir` tells which. Send a file with `body: { file: path }`. A folder is its files: `fs.list(path)` names each one, by its path from the folder, in the byte order of the paths, and ``body: { file: `${path}/${f.path}` }`` sends one, or `body: { tar: path }` sends them all as one tar stream. A folder's hash is the SHA-256 of one line per file, in that order: the path, a NUL byte, the file's SHA-256 in hex and a newline. So an empty folder inside adds nothing, and `fs.sha256(path)` gives the same hash. A symlink in the folder counts as the file it points to. steier refuses one that leads out of the project, to a folder or to nothing, and a program meets that as `E_ASSET` at plan.

## Checking a provider

- `steier schema` lists the providers the program names, with their sources, pins, types, reads and components. `steier schema notes.note.Note` prints one type, and `steier schema notes.Thread` names a component's file. The list comes from reading the `steier.provider` sources and each `components.js`, without running the program.
- With `STEIER_JOURNAL_DIR` set, each driver call writes an ajar journal of everything that crossed into and out of its sandbox. Search it for a secret's value to check that the driver never sees one.
- To test a provider, start a fake of its API with Go's `httptest` and apply a program against it, as `TestExampleProvider` does.
