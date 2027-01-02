# Write a provider

A provider teaches steier to manage a new kind of thing. It is a folder with a `schema.json` that says what it offers and a `driver.js` that calls the platform's API. This guide walks through the provider for a small notes API in [`docs/example-provider/notes`](https://github.com/JayJamieson/steier/tree/main/docs/example-provider/notes). [Provider API](provider-api.md) is the full contract, and `providers/slicer` in the repository is a larger provider to read.

The notes API has four endpoints, each behind a bearer token: `POST /notes`, `GET /notes?tag=`, `PUT /notes/<id>` and `DELETE /notes/<id>`.

## Create the folder

Make a folder in your project. A program names it by its path from the file that calls `steier.provider`.

```text
providers/notes/
  schema.json
  driver.js
```

## Describe what the provider offers

Write `schema.json`. Name the provider, list the config a program passes, and describe each type's props and outputs.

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

Choose the flags with the plan in mind:

- Mark a config key or prop `required` if the provider cannot work without it. The notes example leaves this out.
- Mark a secret config key or prop `secret`, or `secretOk` if it may also be plain text. Any other field refuses a secret handle.
- Mark a prop `replace` if the platform cannot change it in place.
- Mark an output `echo` when it always equals a prop, so the plan knows it before a create. Mark one `stable` when an update never changes it, so it stays known through an update. What depends on such an output then plans without waiting for apply.
- Give a list output `of` and an object output `fields`, so a program can index them before they exist.
- Mark a type `stateful` if deleting its thing loses data, and list the error codes worth a retry in `transient`.

[Provider API](provider-api.md#schemajson) lists every key and flag.

## Write the driver

Write `driver.js` as an ES module. Import `request` from `steier:http` to reach the API.

```js
import { request } from "steier:http";

function api(config) {
	const auth = { Authorization: { $join: ["Bearer ", config.token] } };
	return async (method, path, opts = {}) => {
		const r = await request({ method, url: config.url + path, headers: auth, response: "json", ...opts });
		if (r.status === 404 && opts.missingOk) return null;
		if (r.status < 200 || r.status > 299) throw new Error(`${method} ${path}: ${r.status} ${JSON.stringify(r.body)}`);
		return r.body;
	};
}
```

`config.token` is a secret handle, not the token. `$join` builds the header from it, and steier puts the value in the request in Go. `request` does not throw on a 404 or a 500, so check `status`.

### Create and update in apply

`apply` gets `op`, `"create"` or `"update"`, and returns the thing's ID as `physical` and every output in the schema.

```js
async function findByTag(call, tag) {
	const notes = await call("GET", "/notes", { query: { tag } });
	return notes.find((n) => n.tag === tag) ?? null;
}

export async function apply({ op, tag, config, props, prior }) {
	const call = api(config);
	const body = { title: props.title, body: props.body ?? "", tag };
	let note;
	if (op === "update") {
		note = await call("PUT", `/notes/${prior.physical}`, { body });
	} else {
		note = (await findByTag(call, tag)) ?? (await call("POST", "/notes", { body }));
	}
	return { physical: note.id, outputs: { id: note.id, title: note.title } };
}
```

On a create, look for a thing that already carries `tag` before you make one. steier saves the state after each call, so a run that crashed after the `POST` and before the save left a note behind. The next run finds it by its tag instead of making a second.

### Report drift in refresh

`refresh` says whether the thing still exists and how it differs from what the state recorded. It gets no config of its own, so use `prior.config`.

```js
export async function refresh({ tag, prior }) {
	const note = await findByTag(api(prior.config), tag);
	if (!note) return { exists: false };
	const drift = note.body === (prior.props.body ?? "") ? [] : ["body changed outside steier"];
	return { exists: true, drift, outputs: { id: note.id, title: note.title } };
}
```

### Delete in destroy

`destroy` deletes the thing. Treat a thing that is already gone as deleted.

```js
export async function destroy({ prior }) {
	await api(prior.config)("DELETE", `/notes/${prior.physical}`, { missingOk: true, response: "text" });
	return null;
}
```

### Answer reads

`read` answers a read a program makes, such as `notes.note.count()`. Return a value that fits the read's `result`.

```js
export async function read({ config }) {
	return (await api(config)("GET", "/notes")).length;
}
```

### Adopt existing things, if you can

To let a program take over a thing that already exists with the `adopt` option, export `import`. It changes nothing. It reports the thing under `physical` as steier would have recorded it.

```js
async function importThing({ config, physical }) {
	const note = (await api(config)("GET", "/notes")).find((n) => n.id === physical);
	if (!note) throw Object.assign(new Error(`no note ${physical}`), { name: "E_NOT_FOUND" });
	return { physical: note.id, props: { title: note.title, body: note.body }, outputs: { id: note.id, title: note.title } };
}
export { importThing as import };
```

Leave out of `props` each prop the schema marks `writeOnly`, and each prop that has the value a program gets by leaving it out. Without `import`, every `adopt` of the provider's types fails with `E_NO_IMPORT`. The example notes provider has no `import`.

## Make each call safe to repeat

steier may run any call again after a crash, an interrupted run or a `retry`. Write each one so that running it twice ends where running it once does.

- On a create, find a thing that carries `tag` before making a new one.
- On a delete, treat "not found" as done.
- Find an adopted thing by `prior.physical`. steier did not make it, so it does not carry the tag.
- Before you undo something that may already be gone, such as a command on a deleted VM, check that it exists, and do nothing when it does not.

## Report errors with codes

Give a thrown `Error` a `name` that is a code, and steier reports that code. End the message with a line `fix: ...` to tell the user what to do next.

```js
function coded(code, message, fix) {
	return Object.assign(new Error(fix ? `${message}\nfix: ${fix}` : message), { name: code });
}
throw coded("E_OWNED", "a note titled Welcome exists that this stack did not make", 'adopt it with { adopt: "n7" }');
```

- Throw `E_OWNED` from a create that finds a thing by its name that this stack did not make.
- Throw `E_RESOURCE_GONE` from an update whose thing is gone. Do not create it again, because the plan showed an update.
- List codes that a second try can fix, such as `E_RATE_LIMITED`, in `transient` in `schema.json`.

## Use the provider

Name the folder in `steier.js`, and set the secret.

```js
const notes = steier.provider("./providers/notes", { url: "https://notes.example", token: steier.secret("notes_token") })
const welcome = notes.note.Note("welcome", { title: "Welcome", body: "hello" })
export const count = notes.note.count()
```

```sh
steier secret set notes_token < token.txt
steier schema notes.note.Note
steier plan
```

`steier schema` lists the providers the program names, with their types, reads and components, without running the program. `steier schema notes.note.Note` prints one type as steier read it.

## Test the provider

1. Start a fake of the platform's API. In Go, `httptest.NewServer` does this.
2. Point the provider's `url` at the fake, and run `steier apply --yes`, a second `steier apply`, a changed program, `steier refresh --check` and `steier destroy --yes`.
3. Check that the second apply reports `converged in 1 round(s)`, that `refresh --check` exits with 2 after you change a thing behind steier's back, and that `destroy` leaves the fake empty.
4. Set `STEIER_JOURNAL_DIR` to a directory and search the journals for your secret's value. A driver that handles secrets correctly never has it.

`TestExampleProvider` in [`cmd/steier/e2e_test.go`](https://github.com/JayJamieson/steier/blob/main/cmd/steier/e2e_test.go) runs these steps against the notes provider.

## Publish the provider

A program can load a provider from a folder of a GitHub repository at a ref, or from an https archive, as well as from a folder of the project. [Remote providers and steier.lock](remote-providers.md) covers how a program pins one.

- In a repository, any folder with a `schema.json` is a provider. `github.com/acme/infra/providers/notes@v1` is `providers/notes` at the tag `v1`. Tag releases, so programs pin a tag and move to the next with `steier lock --update`.
- As an archive, pack the folder as a gzipped tar, with `schema.json` at its root or inside the one folder at its root, such as `tar czf notes-1.0.tgz notes`. Serve it over https, and never change what a URL serves. A pinned URL that serves other files fails with `E_LOCK_MISMATCH`.
- Keep the folder's files, folders and symlinks inside it. steier refuses an archive with an absolute path, a `..` part, a symlink out of the folder, a hard link or a device, a download over 100 MiB, an archive that unpacks to over 1 GiB, or a provider folder over 64 MiB. A refused fetch is `E_PROVIDER_FETCH`.
