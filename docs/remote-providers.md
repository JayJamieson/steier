# Remote providers and steier.lock

A program can name a provider by a folder of a GitHub repository, or by the URL of an archive, instead of a folder in the project. `steier lock` pins each such source in `steier.lock`, and every other command loads it by that pin. This guide shows how to name, pin, update and drop a remote provider.

## Name a provider on GitHub

Write the source as `github.com/<owner>/<repo>/<path>@<ref>`:

```js
const slicer = steier.provider("github.com/JayJamieson/steier/providers/slicer@main", {
  url: "/var/run/slicer/slicer.sock",
  token: steier.secret("slicer_token"),
})
```

`<ref>` is a branch, a tag or a commit. Leave out `/<path>` for a provider at the repository's root, and `@<ref>` for the default branch.

To name a gzipped tar archive instead, write its URL, such as `"https://example.com/slicer.tgz"`. The archive holds `schema.json` at its root, or in the one folder at its root.

steier finds every source without running the program, so write the source as a string in the call, as a conditional on `steier.stage` between sources, or as a `const` at the top of the same file bound to one of those. [The reference](reference.md#providers) has the rules.

## Pin it

Run `steier lock`:

```sh
steier lock
```

```text
pinned   github.com/JayJamieson/steier/providers/slicer@main  slicer at b89376cd53da, sha256 62aeef6af6bd
```

`steier lock` asks GitHub for the commit that the ref names, fetches that commit, and writes the commit and a SHA-256 digest of the provider folder to `steier.lock`. Your commit and digest will differ from the ones shown here. Commit `steier.lock`.

Until you run `steier lock`, `plan`, `apply` and `schema` fail on the source:

```text
steier: E_PROVIDER_UNLOCKED: steier.js:1:16: github.com/JayJamieson/steier/providers/slicer@main has no pin in steier.lock: run steier lock
  fix: run steier lock, and commit steier.lock
```

Run `steier lock` again whenever you add or change a remote source. One run pins the sources of every stage.

## Check what a command loads

`steier schema` lists each provider with its source and pin:

```sh
steier schema
```

```text
slicer  github.com/JayJamieson/steier/providers/slicer@main at b89376cd53da, sha256 62aeef6af6bd
  type  slicer.vm.Download
  type  slicer.vm.Exec
  type  slicer.vm.File
  type  slicer.vm.VM
  read  slicer.groups.getGroup
```

## Fetch from a private repository

Set `GITHUB_TOKEN` to a token that can read the repository:

```sh
export GITHUB_TOKEN=...
steier lock
```

steier sends the token with each request to the GitHub API, and never with an archive URL. Any command fetches a pinned commit when the cache lacks it, so set the token for every command on a machine with an empty cache, such as a CI runner.

For GitHub Enterprise, set `STEIER_GITHUB_API` to its REST API's base URL. The default is `https://api.github.com`.

## Move to the branch's current commit

A pinned source keeps its pin, even after its branch moves. `steier lock` reports it as `kept`. To move every remote source to what its ref names now, run:

```sh
steier lock --update
```

```text
updated  github.com/JayJamieson/steier/providers/slicer@main  slicer at 9b5f83677769, sha256 ea4e9bc8f327
         was slicer at b89376cd53da, sha256 62aeef6af6bd
```

Review the change to `steier.lock` as you would review a change to the program. A plan saved before the update fails with `E_PLAN_STALE` at `steier apply --plan`, because the provider it used has changed.

## Use a local folder in one stage

Bind the source to a conditional on `steier.stage`:

```js
const source = steier.stage === "local" ? "./providers/slicer" : "github.com/JayJamieson/steier/providers/slicer@main"
const slicer = steier.provider(source, { url: "/var/run/slicer/slicer.sock", token: steier.secret("slicer_token") })
```

The `local` stage loads the folder in the project, and every other stage loads the pinned source. A local folder has no pin, because git versions it with the program. One stage can have only one source for each provider name. Two give `E_PROVIDER_VERSION_CONFLICT`.

## Stop using a remote provider

Remove the `steier.provider` call and the resources that use it, then run `steier lock`:

```text
dropped  github.com/JayJamieson/steier/providers/slicer@main  slicer at 9b5f83677769, sha256 ea4e9bc8f327
```

The state records the source and the pin that each provider was applied with. The next `steier apply` deletes the resources through the provider at that pin, and so do `steier destroy` and `steier refresh`, fetching it again when the cache lacks it.

## Understand the cache

steier keeps each fetched provider folder in a cache, keyed by the folder's digest, so projects and worktrees on one machine share a copy. The cache is `$STEIER_CACHE_DIR`, or `steier` in your user cache directory, such as `~/.cache/steier` on Linux.

Only `steier lock` resolves a ref. Every other command that loads the provider takes the folder that the pin names from the cache, or fetches it when the cache lacks it, as on a fresh checkout. A GitHub source is fetched at its pinned commit, so a branch or tag that moved changes nothing until `steier lock --update`. An archive URL is fetched as it is now. A fetched or cached folder whose digest differs from its pin fails with `E_LOCK_MISMATCH`, as when an archive URL now serves another file. If the archive changed on purpose, run `steier lock --update` and commit `steier.lock`.

[Project files](project-files.md#steierlock) describes the format of `steier.lock`.
