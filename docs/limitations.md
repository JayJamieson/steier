# Limitations

This page lists what steier cannot do at this release, what each limit means for a project, and the workaround where there is one.

## Programs

### Programs are JavaScript files only

The entry module is `steier.js`, and steier loads only `.js` files. It ignores a `steier.ts`, and an import of a `.json` file, of an npm package such as `lodash`, or of anything in `node_modules` is `E_IMPORT`.

Write the program as ES modules that import each other by paths starting with `./` or `../`. To use TypeScript, compile it to such modules yourself and let steier load the `.js` output. To use data from a JSON file, export it from a `.js` module.

### Every JavaScript file in the project is parsed

steier parses every `.js` file in the project when it loads the program, including files nothing imports. It skips folders whose names start with `.`, the folders `out` and `node_modules`, and provider folders. A syntax error in any other `.js` file fails `plan`, `apply`, `schema` and `lock` with `E_SYNTAX`. Commands that do not load the program, such as `status`, `refresh`, `destroy` and `secret`, still run.

Keep JavaScript that is not part of the program in a folder steier skips.

### A program has no console, network or files

The plan sandbox has none of ajar's platform globals, so `console`, timers, `URL` and `TextEncoder` are undefined in `steier.js` and in components. A program cannot send a request or read a file. Reading the clock or `Math.random` is `E_NONDETERMINISTIC`.

To see a value while you write a program, export it. `steier plan` prints the outputs. To use something from outside the project, use a provider's read. To react to a file's content, use `steier.asset`, whose hash changes when the file does.

### One pass of the program has 10 seconds

A pass that runs longer stops with `sandbox: deadline exceeded`, and the command fails. steier runs the program again after each read, asset, adoption and other stack it meets, and once for each preview, so a slow program slows every plan several times over.

Keep computation in `steier.js` small.

### A plan cannot see past a plain cut

When the program does something with a value known only after apply that the planner cannot follow, such as arithmetic, the pass ends there, and the plan shows only what comes before it. A decision on such a value is previewed both ways, up to four combinations in all. At apply, a round whose changes fit no preview ends `incomplete`, and the next plan needs its own approval. [Program API](reference.md) lists what cuts.

Branch on values known at plan, such as `steier.stage` or a read, where you can.

### A read does not see what the same command creates

steier runs each read once for each distinct name, config and arguments in a plan, and once in an apply run, and reuses the answer for the rest of that plan or run. An `apply` at a terminal plans first, so it runs each read twice: once for the plan it shows, and once for the run. An `apply` that ends `incomplete` runs them again for the next plan it prints. A read that counts things, run in an `apply` that creates some, reports the count from before the apply. A read whose arguments hold a value known only after apply runs once that value exists.

Run `steier plan` or `steier apply` again to read again.

## Providers

### There is no registry

A provider comes from a folder of the project, a folder of a GitHub repository at a ref, or a gzipped tar at an `https://` URL. There is no registry to search, and a bare name such as `"slicer"` is `E_PROVIDER_SOURCE`. steier fetches GitHub sources through the GitHub API, or the API that `STEIER_GITHUB_API` names, such as GitHub Enterprise's. It does not use git, so a repository on another host can be used only as an archive URL.

### A provider is a JavaScript folder

steier runs providers only as folders of JavaScript, and none is compiled into the binary. It cannot load a provider written in Go or another language, or a Terraform provider.

### A driver can only speak HTTP and read project files

A driver reaches the world through `steier:http`, over TCP or a unix socket, and `steier:fs`, which reads project files. It cannot run a local command, open SSH or a raw socket, or write a file except from a response body. It cannot import npm packages or Node modules. Its sandbox has `crypto.getRandomValues` and `crypto.randomUUID` but no `crypto.subtle`, so request signing with HMAC, such as AWS Signature Version 4, needs its own JavaScript implementation.

A platform without an HTTP API needs a service in front of it that has one.

### One stage uses one version of a provider

Two sources that give the same provider name in one stage are `E_PROVIDER_VERSION_CONFLICT`. A stage cannot move half its resources to a new version of a provider.

Use a conditional on `steier.stage` to move one stage at a time.

### steier trusts what a driver returns

steier does not check that `apply` returns every output the schema lists, or that `refresh` returns outputs of the right types. A program that reads a missing output gets `undefined`. steier also ignores a `schema.json` key it does not know, so a misspelt flag has no effect.

## State and secrets

### State is on one machine unless you add a store

Without `state` in `steier.json`, each stage's state is in `.steier/` on the machine that ran `apply`. steier ships no state store, only an example for an HTTP API, and a store must be a folder of the project. steier has no command to move state between stores.

[Share state between machines](shared-state.md) sets one up, and [Write a state store](stores.md) writes one.

### Secrets are always local

Each machine keeps each stage's secrets in `.steier/stages/<stage>/secrets.json`, or takes them from `STEIER_SECRET_<NAME>`. steier reads no secret manager, and a state store holds no secret. Every machine and CI runner that applies a stage needs every secret it uses.

A new value of a secret in a provider's config, such as Slicer's `token`, changes no resource, so steier does not notice it.

### The local state file needs a Unix system

Without a store, steier takes a `flock` on the stage's lock file and on `state.json.lock` before each write. On a system that is not Unix, both fail, so `apply`, `destroy`, `refresh --write`, `stage rm`, `status` and `abort` cannot run. A state store's lease needs no `flock`.

Use a state store on such a system.

### A shared lease depends on clocks

A machine whose clock runs more than 4 minutes ahead of the lease holder's can take over a live lease, and both runs may call providers before the holder stops. A crashed run's lease holds the stage for 5 minutes. [Share state between machines](shared-state.md#keep-clocks-in-sync) has the details.

Run NTP on every machine that shares a store.

### Nothing orders applies across stacks

A stack that reads another with `steier.outputs` records itself as a consumer, and the other stack cannot drop an output it uses. steier does not apply stacks in order, and it takes no lock on the stack it reads. A consumer sees a changed output as ordinary changes at its next plan.

Apply stacks in order, one at a time, from CI.

## Apply

### Every ready change in a round runs at once

steier has no limit on how many changes run together. A program that declares 50 VMs with no dependencies between them sends 50 create requests at once, and an API with a rate limit may refuse some.

Give the provider's rate-limit code in `transient` and the resources a `retry` option, or chain groups of resources with `dependsOn`. The Slicer provider declares no transient codes.

### A round waits for its slowest change

The next round starts only when every change of the current round has finished. One slow create holds up resources that do not depend on it.

### A failed change stops the apply

When a change fails, the other changes of its round finish, and the apply stops with `failed`. steier does not go on with resources that do not depend on the failure. Fix the cause and run `steier apply` again.

### Deletes and refreshes run one at a time

`destroy`, the deletion of resources that left the program, and `refresh` handle one resource at a time, so their time is the sum of every call. A failed delete stops the rest.

### An apply has at most 50 rounds

An apply that has not converged after 50 rounds fails with `gave up after 50 rounds`. A chain of resources that each wait on the one before needs a round for each link.

### Each provider call has 20 minutes

A create, update or delete with no `timeouts` option and no timeout in its type's schema fails with `E_TIMEOUT` after 20 minutes. A read, an import and a refresh always have 20 minutes.

Each request a driver sends through `steier:http` also has a limit, 10 minutes unless the driver sets `timeout`. A request past it fails the call with `E_HTTP`, whatever the `timeouts` option says. The Slicer driver sets a longer limit only on a VM create, so a Slicer Exec whose command runs longer than 10 minutes fails.

Set the `timeouts` option on a resource that takes longer, when each of its driver's requests finishes within the request's limit.

## Drift and adoption

### plan and apply do not look at what is live

steier plans from its state, not from the platform. A thing changed or deleted outside steier looks unchanged to `plan` until `steier refresh` asks the provider. An update of a thing that is gone fails, with `E_RESOURCE_GONE` from a provider that reports it.

Run `steier refresh --check` to look for drift, and `steier refresh --write` to record it. The next `apply` then updates drifted resources and creates gone ones.

### What an update repairs is up to the provider

After `refresh --write`, `apply` calls the provider's update with the program's props. A provider that cannot change the thing in place may change nothing. The Slicer provider's VM update, for example, only records the VM's outputs again.

### Adoption is one resource at a time

A resource takes over a thing that exists with the `adopt` option in the program, by its physical ID. steier has no command to import many things at once, and it does not write program code for them. A provider adopts only the types its driver's `import` supports. The Slicer provider adopts VMs and nothing else.
