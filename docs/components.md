# Components

A component is a function that declares a group of resources under one ID. Every key it declares starts with that ID and a `/`, so a component can run twice under two IDs without a clash. A program makes one with `steier.component`, and a provider ships them in `components.js` for programs to call on an instance.

```js
const notes = steier.provider("./providers/notes", { url: "https://notes.example", token: steier.secret("notes_token") })

// a component of the program
steier.component("docs", () => notes.note.Note("index", { title: "Docs" }))

// a component of the provider, from its components.js
export const launch = notes.Thread("launch", { title: "Launch", posts: ["plan", "go"] })
```

The first call declares `notes.note.Note:docs/index`. The second declares `notes.note.Note:launch/post-1`, `notes.note.Note:launch/post-2` and `notes.note.Note:launch/index`.

## steier.component

```js
steier.component(id, fn)
```

| Argument | Meaning |
| --- | --- |
| `id` | The prefix. steier turns it into text, so `3` gives `3/`. A value known only after apply cuts the pass at the call. |
| `fn` | A function of no arguments. A value that is not a function is `E_PROGRAM`. |

`steier.component` calls `fn` and returns what `fn` returns. Every resource that `fn` declares, directly or through functions it calls, has the key `<type>:<prefix><id>`, where the prefix is `<id>/`. Components nest, so a resource `x` inside `steier.component("inner", ...)` inside `steier.component("outer", ...)` is `<type>:outer/inner/x`.

Two resources with one key are `E_DUPLICATE_KEY`, so calling a component twice with the same ID fails at the second call's first resource. `renamedFrom` names the old key with its prefix, such as `notes.note.Note:docs/index`.

## Call a provider's components

```js
instance.Name(id, args)
```

| Argument | Meaning |
| --- | --- |
| `id` | A non-empty string. Another value is `E_PROGRAM`, and one built from a resource output is `E_ID_DERIVED`. |
| `args` | One object of arguments. `undefined` and `null` give `{}`. A third argument is `E_PROGRAM`. |

steier runs the component as `steier.component(id, ...)` runs its function, with the ID, the arguments and the instance it was called on, and returns what the component returns. Every instance of the provider has every component. A name that is neither a component nor a service of the provider's types and reads is `E_UNKNOWN_TYPE`.

The component gets the caller's instance, so what it declares with the provider's own types uses the caller's config. A type or read of an instance whose config lacks a `required` key is `E_PROVIDER_NEEDS_CONFIG`, but the instance's components still run.

A provider may offer only components. Its `schema.json` has a `name` and nothing else, and it has a `components.js` and no `driver.js`. A program loads it with its source alone, such as `steier.provider("./providers/site")`. Config for it, even `{}`, is `E_PROVIDER_NO_CONFIG`.

## List the components

`steier schema` reads each `steier.provider` source and each `components.js` without running the program.

```text
$ steier schema
notes  ./providers/notes, sha256 647c973b405e
  type  notes.note.Note
  read  notes.note.count
  component  notes.Thread
```

`steier schema notes.Thread` prints the component's file:

```json
{
  "component": "notes.Thread",
  "file": "providers/notes/components.js"
}
```

`steier schema notes` prints the provider's schema with a `components` list of names, and `steier schema --json` lists each provider's components as full names, such as `notes.Thread`.

## Write components.js

```js
// providers/notes/components.js
import { listOf } from "./lib/list.js";

export function Thread(id, { title, posts }, notes) {
	const ids = posts.map((body, n) => notes.note.Note(`post-${n + 1}`, { title: `${title} ${n + 1}`, body }).id);
	return notes.note.Note("index", { title, body: listOf(ids) }).id;
}
```

A component is `function (id, args, instance)`. It declares resources through `instance`, with the provider's types, reads and other components, and it gets everything else from `args`, other providers' instances included.

### Exports

- Every export of `components.js` is a component, named by its export name. A re-export with `export * from` counts, and leaves out the other module's default.
- Every export must be a function. An export that is not is `E_PROVIDER_LOAD` when the program runs.
- A default export, an export named `then`, or an export with the name of a service of the provider's types and reads, such as `note` in the notes provider, is `E_PROVIDER_LOAD` when steier loads the provider.

### Imports

`components.js` may import other modules of the provider's folder, with import declarations, by a path that starts with `./` or `../` and stays inside the folder. Anything else is `E_IMPORT`: a bare name such as `lodash`, a path that leaves the folder, a module the folder does not have, or `import()`.

### What a component can use

A component is program code, not driver code. steier rewrites `components.js` and the modules it imports as it rewrites the program's files, and runs them in the plan sandbox with the program. The program's rules hold inside it:

- A value known only after apply flows through it as in the program, and a decision on one is a cut.
- A secret handle goes only to `secret` and `secretOk` fields.
- Reading the clock or `Math.random` is `E_NONDETERMINISTIC`.
- There is no `console`, `steier:http` or `steier:fs`.

From the `steier` global, a component may use `steier.component`, `steier.secret`, `steier.stage` and `steier.asset`. `steier.stage` is the caller's stage. `steier.asset` takes a path from the calling project's directory, not from the provider's folder.

A component loads no provider and reads no other stack. A `steier.provider` call in `components.js` or a module it imports is `E_PROVIDER_SOURCE` when steier loads the provider, and an indirect one is `E_PROGRAM`. `steier.outputs` is `E_PROGRAM`, because its path would resolve against whichever project calls the component. Pass instances and other stacks' outputs in the arguments.

### Error locations

An error inside a component names its file and line in the provider's folder: `providers/notes/components.js:13` for a folder of the project, and `github.com/acme/infra/notes@v1/components.js:13` for a fetched one. So does a resource's location in `steier plan`.

A saved plan covers `components.js` and the modules it imports, so `apply --plan` refuses the plan with `E_PLAN_STALE` if one changed since.
