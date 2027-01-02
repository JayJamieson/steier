# Write a state store

A state store keeps each stage's state somewhere other than `.steier/`, so that several machines can share it. It is a folder with a `store.js` that reads and writes one document per stage. This guide walks through the store for a small HTTP API in [`docs/example-store/http`](https://github.com/JayJamieson/steier/tree/main/docs/example-store/http). [State store API](store-api.md) is the full contract. To use a store, see [Share state between machines](shared-state.md).

## Check that the backend can compare and swap

steier relies on the store to refuse a write that would overwrite a copy it has not read. Pick a backend that can store a document only if it is still at a given version, and only if nothing is there yet, in one request.

The example backend is an HTTP server with one document per path, behind a bearer token:

- `GET` returns the document with its version in `ETag`, or 404.
- `PUT` with `If-Match: <etag>` stores the body if the held version is still that one.
- `PUT` with `If-None-Match: *` stores the body if nothing is held.
- Either `PUT` answers 412 when the condition fails.

Object stores with conditional writes, and databases with a version column, work the same way.

## Create the folder

```text
stores/http/
  store.js
```

Start `store.js` with the request each function sends. `config` comes from `steier.json`, and `config.token` is a secret handle that `steier:http` resolves when it sends the request.

```js
import { request } from "steier:http";

function at({ project, stage, config }) {
	return {
		url: `${config.url}/${encodeURIComponent(project)}/${encodeURIComponent(stage)}`,
		headers: { Authorization: { $join: ["Bearer ", config.token] } },
	};
}
```

Keep one document per project and stage. steier calls the store for every stage of the project, and another project's run may call it for a stage of this one.

## Read the document

`read` returns the document and its version, or `data: null` when the stage has none yet.

```js
export async function read(input) {
	const { url, headers } = at(input);
	const r = await request({ url, headers, response: "text" });
	if (r.status === 404) return { data: null, version: null };
	if (r.status !== 200) throw new Error(`GET ${url}: ${r.status} ${r.body}`);
	return { data: r.body, version: r.headers.etag };
}
```

Ask for `response: "text"`, so the document comes back as the exact string that `write` stored.

## Write only over the version steier read

`write` stores `data` only if the stored version is still `version`, or only if nothing is stored when `version` is `null`. On a mismatch, throw an `Error` named `E_STATE_CONFLICT`.

```js
export async function write(input) {
	const { url, headers } = at(input);
	if (input.version === null) headers["If-None-Match"] = "*";
	else headers["If-Match"] = input.version;
	const r = await request({ method: "PUT", url, headers, body: input.data, response: "text" });
	if (r.status === 412) {
		const e = new Error(`PUT ${url}: the server holds a newer version`);
		e.name = "E_STATE_CONFLICT";
		throw e;
	}
	if (r.status < 200 || r.status > 299) throw new Error(`PUT ${url}: ${r.status} ${r.body}`);
	return { version: r.headers.etag };
}
```

Return the new version. steier passes it back on the next `write`, so a run's writes chain one to the next.

## Name the store in steier.json

Add `state` to `steier.json`. Put each secret in `config` as a handle, because `steier.json` is committed.

```json
{
  "name": "web",
  "stages": ["dev"],
  "state": {
    "store": "./stores/http",
    "config": { "url": "https://state.example", "token": { "$secret": "secret:state_token" } }
  }
}
```

Set the secret on each machine:

```sh
steier secret set state_token < state-token.txt
```

## Test the store

steier has no command that calls a store on its own, so test it through a project against a test instance of the backend.

1. Run `steier status`. It reads the store, and a new stage shows `0 resource(s)`.
2. Run `steier apply --yes`, then `steier apply` again. The second run reports `converged in 1 round(s)` and leaves the document's content as it was. Its version still changes, because taking and releasing the lock are writes.
3. Start a long `steier apply` in one checkout, and run `steier apply` in a second checkout of the same project. The second fails with `E_LOCKED` and names the first run's process, host and lease.
4. Run `steier abort` in the second checkout. The first run stops once its changes in flight finish.

The store passes when each step behaves as described. Check these cases too, because steier depends on each one:

| Call | Expected |
| --- | --- |
| `read` with nothing stored | `data: null` |
| `write` with `version: null` and nothing stored | stores the document and returns a version |
| `read` after that | the same document and version |
| `write` with `version: null` over a stored document | throws `E_STATE_CONFLICT` |
| `write` with the current version | stores the document and returns a new version |
| `write` with an older version | throws `E_STATE_CONFLICT` |

`TestStoreOverHTTP` in [`internal/jsdriver/store_test.go`](https://github.com/JayJamieson/steier/blob/main/internal/jsdriver/store_test.go) checks the example store for these cases against `internal/storetest`, a fake of its HTTP backend. `TestExampleStore` in [`cmd/steier/e2e_test.go`](https://github.com/JayJamieson/steier/blob/main/cmd/steier/e2e_test.go) runs a project through it. Both are Go tests inside the steier module, and a module outside it cannot import `internal/` packages. To run the table against your own store, copy `TestStoreOverHTTP` into a checkout of steier and point it at your store folder and a fake of your backend. Otherwise, test through a project as above.

## Move existing state into the store

steier has no command that moves state between stores. To move a stage that already has state in `.steier/stages/<stage>/state.json`, store that file's contents as the stage's document in the backend, then add `state` to `steier.json`. Do this while no run holds the stage's lock.
