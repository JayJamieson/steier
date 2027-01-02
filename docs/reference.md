# steier reference

A project is a directory with `steier.json` and an entry module, `steier.js`. The program is ordinary JavaScript (ES modules, imports of other `.js` files in the project by a path starting with `./` or `../`). It declares what should exist. `steier apply` makes it so.

## The steier global

| Name | What it does |
| --- | --- |
| `steier.provider(source, config)` | The provider `source` names, such as `steier.provider("./providers/slicer", { url: "/run/slicer.sock", token: steier.secret("slicer_token") })`. `source` is a folder of the project, a GitHub folder at a ref or an archive URL, written so steier finds it without running the program: see Providers below. Its types, reads and components hang off the result: `slicer.vm.VM(...)`, `slicer.groups.getGroup(...)`, `site.StaticSite("blog", { slicer })`. `config` is passed to every call, and may hold secret handles where the provider's schema allows them. A type or read of an instance whose config lacks a field the schema marks `required` is `E_PROVIDER_NEEDS_CONFIG`. An instance keeps its config: for another region or account, call `steier.provider` again with the same source and that config. `instance.with(config)` is `E_NO_WITH`. |
| `steier.provider(source)` | The same as `{}` for config. A provider with only components, and no types or reads, takes no config: config for it, even `{}`, is `E_PROVIDER_NO_CONFIG`. |
| `steier.secret(name)` | A handle to a secret, never its value. Only props marked `secretOk` or `secret` take it, alone or inside a template string. The value comes from `STEIER_SECRET_<NAME>` or from `steier secret set <name>`. A secret that changed shows as an update of every resource whose props take it. |
| `steier.asset(path)` | A file or folder in the project, as `{ path, hash }`, hashed at plan. Pass it to a prop that copies files, such as `source` of `slicer.vm.File`. Editing the file, or any file in the folder, changes the hash, so the resource updates. `hash` is plain data, such as a trigger. A folder's hash covers each file in it by its path and bytes, and a symlink in it counts as the file it points to. One that leads out of the project, to a folder or to nothing is `E_ASSET`. The [provider API](provider-api.md#assets) says how a provider reads a folder. |
| `steier.outputs(path, { stage })` | Another stack's outputs as of its last apply, as plain data, such as `steier.outputs("../core", { stage: steier.stage })`. `path` is the other project's directory from this one's, starting with `./` or `../`, or `"."` for this project. `stage` is always written: `steier.stage` for the stage being planned, or a stage's name such as `"prod"`. See "Other stacks". |
| `steier.component(id, fn)` | Runs `fn` with `id/` prefixed to every resource ID declared inside it, and returns what `fn` returns. |
| `steier.stage` | The stage name, such as `"dev"`. Plain data, safe to branch on. |

## Resources

```js
const web = slicer.vm.VM("web", { cpus: 1, ramGb: 2 })
const page = slicer.vm.File("page", { vm: web.hostname, path: "/srv/index.html", content: "hi" }, { dependsOn: [other] })
```

- The first argument is the ID. It must be a literal string, not built from a resource output (`E_ID_DERIVED`). A resource's key is `<type>:<component prefix><id>`, such as `slicer.vm.VM:web`, and must be unique (`E_DUPLICATE_KEY`).
- Props must exist in the type's schema (`E_UNKNOWN_PROP`). `steier schema <type>` prints them.
- The call returns the resource's outputs. Reading an output the type lacks is `E_NO_SUCH_ATTR`.

The third argument is options, in the only forms they take:

```js
slicer.vm.File("page", { /* props */ }, {
  dependsOn: [nginx],   // what resource calls returned, one or a list. Never a key
  protect: true,        // a plan or a destroy that would delete or replace it fails (E_PROTECTED)
  retain: true,         // leaving the program, or a destroy, forgets it and leaves it live
  renamedFrom: "slicer.vm.File:index",   // its old key: the same resource, moved, with no provider call
  timeouts: { create: "30m", delete: "10m" },   // the longest each of create, update, delete may take
  retry: { attempts: 5 },   // tries, 1 to 50, of an error the provider declares transient. 5 means the same
  adopt: "vm-3",            // take over what exists, by its physical ID, changing nothing
})
```

- `dependsOn` is for an order no value expresses. Props that use another resource's outputs already wait for it.
- `protect` is steier's own guard, kept in the state, so it still holds once the program stops declaring the resource. Turning it on or off with nothing else changed is a `mark` in the plan, with no provider call. Taking it off is a deploy of its own: a plan that takes it off and replaces or deletes the resource fails. `steier stage rm` refuses a stage holding a protected resource, and `--force` forgets it, deleting nothing, as it does every other resource.
- `retain`: once the resource leaves the program, or on a destroy, steier drops its row and calls no provider. The plan shows it as a `forget` and names its physical ID, so it can be found again. steier then knows nothing of it. A replace still deletes it: `protect` guards against that. `protect` is checked first: a resource that is both is neither deleted nor forgotten while it is protected. Turning `retain` on or off alone is a `mark`, as with `protect`.
- `renamedFrom` is the key the resource had, with its component prefix, such as `slicer.vm.File:site/index`, and of the same type. The plan shows a `move`, and apply gives the row the new key with no provider call. The row keeps its generation, and rows that depended on the old key now name the new one, so nothing else changes. A prop that differs too is an update or a replace after the move. Once applied the option does nothing, and it can be taken off. When neither key has a row, as in a new stage or after a destroy, the resource is created. It is `E_RENAME` when both keys have a row, when the old key is still declared, or when two resources name the same old key.
- `timeouts` takes `create`, `update` and `delete`, each a duration in whole numbers with units `h`, `m`, `s` or `ms`, such as `"30m"` or `"1h30m"`. One left out is the type's own, which `steier schema <type>` shows, and with neither a provider call has 20 minutes. A replace's delete keeps to the delete timeout and its create to the create timeout. A call past its timeout fails with `E_TIMEOUT`. What it started is left as a crash would leave it, and running apply again picks it up. The row keeps the option, so the delete after the program drops the resource keeps to it too. Changing only `timeouts` is a `mark`.
- `retry` counts tries, the first included, of a create, update or delete that fails with an error its provider declares transient, such as a rate limit. It waits 1s before the second try and doubles the wait each time, up to 30s. Any other error, and a call past its timeout, is not tried again. Without the option a call is tried once. A failure after the last try says how many there were. `steier abort` and Ctrl-C stop the retries. The row keeps the option, as it keeps `timeouts`, and changing only `retry` is a `mark`.
- `adopt` is the physical ID of a thing that exists, such as a VM's hostname, for the resource to take over when its key has no row. The plan asks the provider what is live under that ID, and shows an `adopt`. Apply records a row from it with no provider call, so the thing becomes the resource, with a new generation. A prop that differs from what is live is an update after the adoption, in the same plan, and a `replace` prop that differs is a replace, which deletes the adopted thing. A prop the platform never gives back, such as a password, is `writeOnly` in `steier schema <type>`: the adoption takes the program's value for it and the plan lists it as `uncompared`. From then on the row holds it, so a later change of it updates or replaces as usual. Once the key has a row the option does nothing, and it can stay. `retain` and `adopt` go together: the physical ID a forget prints is what an adopt takes back. The ID must be known before apply: one known only after apply is `E_OPTION`. A provider that cannot import the type fails the plan with `E_NO_IMPORT`, and an ID another row of the stage already has with `E_ADOPT`, since two rows would delete one thing twice. Use `renamedFrom` to give a row a new key.
- There is no other option. An unknown one, or a known one in another form, is `E_OPTION`.

## Components

```js
const site = steier.provider("github.com/acme/web/site@v1")   // a provider with only components
export const blog = site.StaticSite("blog", { slicer, page })   // keys inside start with blog/
```

A provider's `components.js` exports its components, and a program calls them on an instance of the provider. A component gets the ID, one object of arguments and the instance it was called on, and runs as `steier.component(id, ...)` would run it. It loads no provider of its own and reads no other stack: the caller passes the instances and outputs it uses in the arguments. A component is program code, so pending values, cuts and the secret rules work inside it as in the program, and an error inside one names its file in the provider folder. `steier schema` lists each provider's components, and [Components](components.md) is the contract for writing them.

## Known and pending values

An output is **known** when the state has it and the resource is unchanged, and **pending** when it will exist only after apply. Pending values flow into props, template strings, `JSON.stringify` and an array's `join` as placeholders, and apply fills them in round by round. A spread of an object output whose schema names its fields flows field by field. A copy of one value, `{ ...x }`, of a list, a map or an object whose fields the schema does not name is an object known only after apply, and flows as the value it copies did. A spread of one into an object with members of its own is a plain cut, because its keys are known only after apply. A built-in such as `Math.max` on a known value gives a known value that still depends on its resource.

Anything else on a pending value ends the current pass at that line, a **cut**:

- A decision (`if`, `? :`, `&&`, `||`, `===`, `<`, `list.includes(x)` of a list of known values, and so on) is a **boolean cut**. `plan` previews each answer. `startsWith`, `endsWith` and `includes` of text known only after apply, with known text as the argument, ask a question as `===` does: the call cuts nothing, a decision on its answer is a boolean cut, and any other use of the answer, such as `String(answer)`, is a plain cut there.
- Any other use (`.slice()`, arithmetic, `Math.max`, a loop, a spread of a list into a list, `indexOf`) is a **plain cut**. `plan` shows what comes before it. The rest is planned once apply has produced the value.
- `x === null` and `typeof x` on an output are answered from its schema type without a cut. An output is never null, and one that is an object, a list or a map is always truthy. A read whose arguments are pending may find nothing, which is `null`, never `undefined`.

A `try`/`catch` cannot swallow a cut.

A boolean cut's **previews** are the rest of the program run with each answer assumed, at most four combinations. One question about one value is one assumption: `if (x)`, a later `!x` and `x ? "a" : "b"` all ask whether x is truthy, so they make two previews, not more. What an answer settles needs no assumption of its own: text that is not truthy is `""`, so `x === "prod"` is false in that preview, and a read that found nothing is `null`. Two different values, or two different questions of one value (is the text empty, is it `"prod"`), are one assumption each. A decision that would make a fifth combination is a plain cut. The plan shows each preview's assumptions, in the order they were made, as `truthy:<value>`, `eq:<value>:<operand>` and so on.

At apply, once the values land, the program runs again. When what it does past the cut fits a preview the plan showed, apply goes on. Otherwise it ends `incomplete` with the next plan. Branch on what is known at plan, such as `steier.stage` or a read, rather than on a created value, for fewer cuts.

## Reads

A read, such as `slicer.groups.getGroup({ name: "vm" })`, asks the provider about something steier does not manage. Its result is a plain, known value. A read whose args hold a value known only after apply runs after apply, and its result is pending until then. When the read's schema declares its `result`, a pending result's fields are typed, as outputs are, and reading one it does not declare is `E_NO_SUCH_ATTR`. A failed read stops the plan with `E_READ` or the provider's code, and so does a result that does not fit its schema.

## Outputs

Every named `export` of `steier.js` is an output of the stack, such as `export const url = web.url`. A default export that is an object adds each of its members as an output, as `export default { url, policy }` does. Any other default export, such as a list, or a member with the name of a named export, is `E_OUTPUTS` at the export. `plan` and `apply` print them, and an apply that converges saves them in the stage's state, where other stacks read them. `steier status` shows them.

## Other stacks

```js
const core = steier.outputs("../core", { stage: steier.stage })
const web = slicer.vm.VM("web", { cpus: 1, ramGb: 2 })
slicer.vm.File("env", { vm: web.hostname, path: "/etc/app.env", content: `DB=${core.dbIp}` })
```

- `steier.outputs` reads what the other stack's `steier.js` exported at its last apply, from its state, through the store its `steier.json` names. The values are known at plan: branch on them, compute with them, pass them to props.
- `path` is read from this project's directory. `steier.outputs(".", { stage: "prod" })` is this project's prod, read from its dev.
- The plan lists each stack it reads and the outputs it uses, and pins each one. A saved plan is `E_PLAN_STALE` when one of them has changed by apply. An output it doesn't use can change freely.
- `E_STACK_GONE`: there is no project at the path, it has no such stage, or nothing is deployed there, never applied or destroyed. Apply it first. `E_OUTPUT_MISSING`: it has no output of that name, at the line that reads it. The message lists the ones it has. `E_STACK_CYCLE`: two stacks read each other, directly or through others, or a stack reads its own stage. Move what they share into a third.
- An apply records this stage as a consumer in each stack it reads, with the outputs it uses, before it changes anything. A stack can't stop exporting an output a consumer uses, or be destroyed or `stage rm`ed while it has consumers: `E_HAS_CONSUMERS`, naming them. Once the consumer stops reading an output and applies, or is destroyed, its record goes.
- An output that holds a secret handle is not passed to another stack: reading it is `E_SECRET_OUTPUT`. Set the secret in the reading stack too, with `steier secret set`, and use `steier.secret`. The other outputs of that stack read as usual.
- Nothing else coordinates stacks. A consumer sees a changed output as ordinary changes at its next plan. Applying stacks in order, and never two at once, is CI's job.

## Errors

Every error steier reports is `{ code, at, message, fix }`. `at` is the file and line of the program or of a provider's components, from the project, where there is one, and `fix` is the next step: the command to run or the change to make. `plan --json` and `apply --json` list them as `diagnostics`, and a terminal prints the fix under the message. A fix below names the stage the command ran for as `<stage>`. A site that knows a better fix, such as the name nearest a misspelt one, or the ID to adopt that a provider gives, says it in place of the one here.

| Code | When | Fix |
| --- | --- | --- |
| `E_PROGRAM` | The program threw, wrote to a resource's outputs, called `steier.provider` indirectly, or called a component with other than a string ID and one object of arguments. | fix the line the error names |
| `E_SYNTAX` | A file of the program, or of a provider's components, does not parse. | fix the syntax at the line the error names |
| `E_NONDETERMINISTIC` | The program read the clock or `Math.random`. A fixed `new Date(...)` is fine. | take times and random values from a resource or a read, or write them out |
| `E_IMPORT` | An import in the program of a file the project does not have, of a module in a provider folder, or by a path not starting with `./` or `../`. Or an import in a provider's components that is not a module of its folder, by a path starting with `./` or `../`, or is an `import()`. | import a .js file of the project, or in a provider's components of its folder, by a path starting with ./ or ../, and call a provider's components on an instance of it |
| `E_UNKNOWN_PROVIDER` | `steier.provider` was reached in a way the loader could not see, or a row's provider is neither named nor recorded. | call steier.provider directly, with its source written out |
| `E_PROVIDER_SOURCE` | A source that is not a literal, a conditional on `steier.stage` between sources or a top-level `const` bound to one, or that is none of the forms. Or a `steier.provider` call in a provider's components, which load none. | write the source in the call, such as steier.provider("./providers/slicer"), and pass a component the instances it uses |
| `E_PROVIDER_LOAD` | A source names no provider steier can use: no folder with `schema.json` at the path, in the repository or in the archive, no `driver.js` for its types and reads, nothing offered at all, or a `components.js` export that is not a function, is the default, or has the name of a service of the provider's types. | point the source at a folder with schema.json, from the directory of the file that names it |
| `E_PROVIDER_NO_CONFIG` | Config for a provider with only components. | call steier.provider with its source alone |
| `E_PROVIDER_NEEDS_CONFIG` | A type or read of an instance whose config lacks a field the schema marks `required`. | give steier.provider the config steier schema `<provider>` lists |
| `E_PROVIDER_UNLOCKED` | A remote source with no pin in `steier.lock`. | run steier lock, and commit steier.lock |
| `E_PROVIDER_VERSION_CONFLICT` | One stage names two sources that give one provider name. | name one source for the provider everywhere, or a conditional on steier.stage between them |
| `E_PROVIDER_FETCH` | `steier lock` or a fetch of a pin failed: the host, the ref, or an archive steier refuses. | check the source and the network, set GITHUB_TOKEN for a private repository, and run the command again |
| `E_LOCK_MISMATCH` | A fetched or cached folder does not have the digest its pin holds. | run steier lock --update if the source moved on purpose, and commit steier.lock |
| `E_UNKNOWN_TYPE` | The provider has no such type, read or component. | call a type as instance.`<service>`.`<Type>`(...); steier schema lists them |
| `E_NO_WITH` | The program called `.with(config)` on an instance. An instance's config is what its `steier.provider` call gives it. | declare another instance with that config: call steier.provider again with the same source and the config that differs |
| `E_UNKNOWN_PROP` | The type has no such prop, or the provider no such config key. | use one of the names the message lists |
| `E_MISSING_PROP` | A declaration leaves out a prop the schema marks `required`, or gives it `undefined`. | add the props the message lists |
| `E_PROP_TYPE` | A prop, or an element or member of one that its schema describes with `of` or `fields`, is given a value known at plan not to be its schema's type: a literal, text joined around a value known after apply, or an output of another type. A value known only after apply whose type the plan does not know fits any prop. | pass a value of the type the message names |
| `E_NO_SUCH_ATTR` | The type has no such output, or an object output or a read's result, whose schema declares its fields, has no such field. | read one of the outputs or fields the message lists |
| `E_ID_DERIVED` | A resource's or a provider component's ID is built from a resource output. | key the resource by a literal, an index or a value known at plan |
| `E_DUPLICATE_KEY` | Two resources share a key. | give one of them another ID, or put one in a steier.component |
| `E_OPTION` | A resource's options name an option there is not, or give one in another form. `steier.outputs` without its stage, or with a path or stage not in its form. | write the option in the form the reference shows |
| `E_OUTPUTS` | The default export of `steier.js` is not an object of outputs, such as a list, or one of its members has the name of a named export. | export each output by name, such as export const url = ..., or export default an object of them |
| `E_ASSET_MISSING` | `steier.asset` names a file or folder that does not exist in the project. | fix the path, from the project's directory |
| `E_ASSET` | `steier.asset` names something steier does not hash: a folder holding a symlink out of the project, to a folder or to nothing, or a file that is neither regular nor a folder. | copy what the symlink points to into the folder, or leave it out |
| `E_RENAME` | A `renamedFrom` cannot move its row: both keys have one, the old key is still declared, or two resources name it. | name the old key in one renamedFrom, and stop declaring it |
| `E_RECREATE_AMBIGUOUS` | A plan deletes a resource of a type its schema marks `stateful`, such as a VM, while it creates one of the same type and props under another key. | add renamedFrom with the old key to keep it, or apply the delete and the create apart |
| `E_PROTECTED` | A plan, destroy or `stage rm` would delete or replace a protected resource. | take protect off in a deploy of its own, then make the change |
| `E_ADOPT` | An `adopt` names a physical ID another row of the stage already has. | use renamedFrom with that row's key to give it a new one |
| `E_NO_IMPORT` | An `adopt` of a type its provider cannot import. | take adopt off, and let apply create the resource |
| `E_NOT_FOUND` | A provider found no such thing: an `adopt` of a physical ID nothing has, or a read of something missing. | check the ID or the read's arguments against what is live |
| `E_SECRET_LEAK` | A secret handle reached a prop or config key that is not `secret` or `secretOk`. | pass the handle only to a prop the schema marks secret or secretOk |
| `E_SECRET_LITERAL` | A `secret` prop or config key got a literal instead of a handle. | pass steier.secret(name), and set the value with steier secret set name --stage `<stage>` |
| `E_SECRET_OP` | A secret handle was used in an operation other than joining text. | pass the handle through unchanged, or join it into a template |
| `E_SECRET_BRANCH` | The program branched on a secret handle. | branch on something known at plan, not a secret |
| `E_SECRET_MISSING` | A secret the program or config names has no value. | ask for its value, and set it with steier secret set, or the variable the message names. Never invent a value |
| `E_SECRET_ROTATED` | `apply --plan`: a secret the plan's props take changed value since the plan. | plan again: the plan shows what takes the secret as an update |
| `E_STACK_GONE` | `steier.outputs` names a project or stage that is not there, or has nothing deployed. | apply that stack first, or fix the path or stage |
| `E_OUTPUT_MISSING` | `steier.outputs` has no output of the name read. | read one of the outputs the message lists, or export it from that stack and apply it |
| `E_STACK_CYCLE` | Two stacks read each other's outputs, or a stack reads its own stage. | move what they share into a third stack |
| `E_HAS_CONSUMERS` | A plan drops an output another stack uses, or a destroy or `stage rm` meets a stack another reads. | change the stacks the message names to stop reading it, and apply them first |
| `E_SECRET_OUTPUT` | Another stack's output holds a secret handle. | set the secret in this stack with steier secret set, and use steier.secret |
| `E_PLAN_STALE` | `apply --plan`: the program, a provider, a provider's pin, the state or another stack's output the plan used changed since the plan. | plan again, and apply the new plan |
| `E_OWNED` | At apply: a create found a thing of its name that this stack did not make, or an update found its thing's name on another resource's. | adopt it with the ID in the message, or change the ID |
| `E_RESOURCE_GONE` | At apply: an update found its thing gone. | run steier refresh --write --stage `<stage>`, then plan again |
| `E_TIMEOUT` | At apply: a create, update or delete ran past its timeout. | apply again to pick up what it started, or raise the timeouts option |
| `E_READ` | A read, or a read of another stack's state, failed with no code of its own, or a read returned a result that does not fit the `result` its schema declares. | the message says what failed; fix it and plan again |
| `E_NO_PROJECT` | The directory has no `steier.json`. | run steier init, or pass --dir with the project's directory |
| `E_STAGE_UNKNOWN` | A `--stage` the project does not have. | run steier stage new `<stage>`, or pass a stage steier stage ls lists |
| `E_STAGE_NOT_EMPTY` | `stage rm` of a stage that holds resources. | run steier destroy --stage `<stage>` first; --force forgets them on purpose and deletes nothing |
| `E_LOCKED` | Another run holds the stage lock. | wait for it to finish, or run steier abort --stage `<stage>` |
| `E_STATE_CONFLICT` | Another run wrote the stage's state since this run read it, and changed more than `consumers` or `lease.abort`. | run the command again, once the other run has finished |
| `E_LOCK_LOST` | Another run took over this run's lease on a shared store, or the lease expired before this run could renew it. | run apply again: it adopts the change in flight by its tag |
| `E_PATH` | A provider named a file outside the project. | give a path inside the project's directory |
| `E_HTTP` | A provider's request could not be sent: a refused connection, a timeout or a bad URL. | check the provider's config, such as its url, and that the service is up |
| `E_FS` | A provider could not read a file of the project. | check the path and the file's permissions |
| `E_FAILED` | An error steier has no code for yet, such as a file it cannot read. | the message says what failed; fix that and run the command again |

The Slicer provider's own codes, besides steier's `E_NOT_FOUND`, `E_OWNED` and `E_RESOURCE_GONE`:

| Code | When | Fix |
| --- | --- | --- |
| `E_SLICER_CONFIG` | The Slicer provider's config lacks `url`, or `group` when the daemon has more than one host group. | give steier.provider the url of the daemon, and a group the message lists |
| `E_SLICER_API` | The Slicer daemon answered with an error, such as 401 for a wrong token. | check the daemon and the token, set with steier secret set slicer_token --stage `<stage>` |
| `E_EXEC_FAILED` | A `slicer.vm.Exec` command exited with a status other than 0. | fix the command, or set allowFailure: true |
| `E_SLICER_FILE` | A `slicer.vm.File` sets `mode` with a `source` that is a folder. | leave mode out: each file of a folder keeps its own permission bits |

## Providers

A provider is a folder with `schema.json` and `driver.js`, and may have a `components.js`. One with only components needs no `driver.js`. The name in `schema.json` is the first part of every type and key it offers. The [provider API](provider-api.md) is the contract for writing one. A program names it by its source:

| Source | Is |
| --- | --- |
| `"./providers/x"`, `"../providers/x"` | A folder of the project, from the directory of the file that names it. It starts with `./` or `../`. |
| `"github.com/owner/repo/path@ref"` | The folder `path` of a GitHub repository at a branch, tag or commit. Leave out `/path` for the repository's root and `@ref` for its default branch. |
| `"https://host/provider.tgz"` | A gzipped tar of a provider folder, with `schema.json` at its root or in the one folder at its root. |

steier ships no provider, so a bare name such as `"slicer"` is `E_PROVIDER_SOURCE`.

A source is a string literal in the call, a conditional on `steier.stage` between sources, or a `const` at the top of the same file bound to one of those, so steier finds every source without running the program:

```js
const notes = steier.stage === "prod" ? "github.com/acme/infra/providers/notes@v1" : "./providers/notes"
const n = steier.provider(notes, { url: "https://notes.example" })
```

A conditional's test compares `steier.stage` with a string, and may combine such tests with `!`, `&&` and `||`. A `let`, an imported name, a name the file binds twice and anything else are `E_PROVIDER_SOURCE`.

Run `steier lock` after adding or changing a remote source, and commit `steier.lock`. It resolves each remote source of every stage, a GitHub ref to its commit, fetches it, and pins it by the commit and a SHA-256 digest of the folder's files. A pinned source keeps its pin, so a branch stays at its pinned commit until `steier lock --update`, and a pin no source names is dropped. Only `steier lock` resolves a ref. Every other command loads a remote provider by its pin, and a remote source with no pin is `E_PROVIDER_UNLOCKED`.

steier keeps fetched folders in `$STEIER_CACHE_DIR`, or `steier` in the user's cache directory. When the cache lacks a pinned folder, as on a fresh checkout, a command fetches the pinned commit or URL again. A fetched or cached folder whose digest differs from its pin is `E_LOCK_MISMATCH`. A private repository needs `GITHUB_TOKEN`, which steier sends to the GitHub API. `STEIER_GITHUB_API` points steier at another API, such as GitHub Enterprise's.

A folder of the project has no pin: it is versioned with the program, and a saved plan covers its files. One stage has one source for each provider name, so two sources that give one name are `E_PROVIDER_VERSION_CONFLICT`. A conditional gives each stage its own. The state records where each provider came from, with its pin, so `destroy` and `refresh` reach one the program no longer names.

## Slicer

The Slicer provider is the folder `providers/slicer` in the steier repository.

| Type | Props | Outputs |
| --- | --- | --- |
| `slicer.vm.VM` | `group`, `cpus`, `ramGb`, `tags`, `userdata` (all replace the VM; `cpus`, `ramGb` and `userdata` are writeOnly) | `hostname`, `ip`, `group` |
| `slicer.vm.File` | `vm`, `path` (both required, both replace), `content` (secretOk) or `source` (an asset, a file or a folder), `mode` (a file only), `uid` | `path`, `sha256`, `files` (a folder's) |
| `slicer.vm.Exec` | `vm`, `run` (both required; `run` secretOk), `env` (secretOk), `uid`, `cwd`, `triggers`, `allowFailure`, `destroy` | `exitCode`, `stdout` |
| `slicer.vm.Download` | `vm`, `path`, `dest` (all required; `dest` inside the project), `triggers` | `dest`, `sha256`, `bytes` |

A VM can be adopted by its hostname. The others cannot (`E_NO_IMPORT`). An update whose VM is gone fails with `E_RESOURCE_GONE`, and so does an update of a File, Exec or Download on it. Slicer reuses hostnames, so an update that finds its VM's hostname on the VM of another resource of the stage fails with `E_OWNED`. Either way `steier refresh --write` drops the row, and the next plan creates it. A File whose `source` is a folder unpacks the folder's files under `path`, as `slicer cp -r` does. Its `sha256` is the folder's asset hash, made on the VM from those files alone, and `files` names them, so a file in `path` that steier did not copy is not drift, and a delete removes only the files, leaving their folders. An update removes the files that have left the folder. Read: `slicer.groups.getGroup({ name })` returns `{ name, cpus, ramGb, count }`. An Exec runs again when its props change, so put what should re-run it in `triggers`. Output from an Exec has every secret value replaced with `***`.

Config: `url` is the daemon's unix socket path (starting with `/` or `./`) or its http(s) URL. `token` is a secret handle sent as a bearer token, usually `steier.secret("slicer_token")` after `steier secret set slicer_token < ~/.slicer/token`. `group` is the default host group, needed when the daemon has more than one.

## Commands

`steier --help` lists them. Each takes `--dir <project>` and `--json`, and the stage-scoped ones take `--stage <name>` (default `dev`).

**The loop.** Edit `steier.js`, run `steier plan --json` and read `diagnostics` first: each is `{ code, at, message, fix }`, so apply the `fix` (see Errors). Then read the plan's `complete`, false when a cut ended the pass before the program's end, its `summary`, the changes counted by action, such as `{ "create": 7 }`, its `changes`, its `stop`, where the cut was, and its `previews`, each a plan of its own. Apply, and read `status`: `converged`, `incomplete` with the next plan in `next`, which another `steier apply` applies, `aborted`, or `failed` with `diagnostics`, one for each change that failed, with its `key` and the keys `blocked` by it, left undone because they wait on it, directly or through one another. A failed `destroy` reports the same. A command's other errors print `{ error, code, diagnostics }`. Exit codes: 0 done, 1 failed, 2 a usage error, or drift for `refresh --check`, 3 incomplete.
