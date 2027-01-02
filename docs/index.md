# steier

steier is infrastructure as code written in plain JavaScript. A project's `steier.js` declares what should exist. `steier plan` shows what would change, and `steier apply` makes it so. Programs run on ajar, a sandboxed JavaScript runtime written in pure Go, so steier is a single binary that needs neither Node nor cgo.

```js
const slicer = steier.provider("./providers/slicer", {
  url: "/var/run/slicer/slicer.sock",
  token: steier.secret("slicer_token"),
})

const web = slicer.vm.VM("web", { cpus: 1, ramGb: 2 })
slicer.vm.File("env", { vm: web.hostname, path: "/etc/web.env", content: `IP=${web.ip}\n` })

export const ip = web.ip
```

This program declares a Slicer VM and a file on it that holds the VM's IP address. `web.ip` is unknown until the VM exists, so the file waits for the VM, and `apply` runs the program again until everything it declares exists. `steier.secret` is a handle, not the token itself. Go reads the token's value only when it sends a request to the Slicer daemon.

A provider is a folder with a `schema.json` and a `driver.js`. A program names it by a path in the project, by a folder of a GitHub repository, or by the URL of an archive, and steier loads it at runtime. No provider is compiled into the binary. The Slicer provider, in `providers/slicer` of the steier repository, is the first.

## Find your way around

- To try steier for the first time, follow [Your first project](getting-started.md). It takes you from install to a VM and back to nothing. Then read the [examples](examples.md).
- To do one task in a project you already have, use the guides: [stages and secrets](stages-and-secrets.md), [remote providers and `steier.lock`](remote-providers.md), [reading another stack's outputs](stacks.md), and [sharing state between machines](shared-state.md).
- To look something up, use the reference: [what a program can say](reference.md), [components](components.md), [the CLI](cli.md), [the files in a project](project-files.md), and [the Slicer provider](slicer.md).
- To teach steier about another platform, write [a provider](providers.md). To keep state somewhere other than the project directory, write [a state store](stores.md).
- To learn why plan and apply behave as they do, read [how steier works](how-it-works.md). [Limitations](limitations.md) lists what steier does not do yet.
- To change steier itself, read [Contributing](contributing.md).

## Install

steier needs Go 1.27.

```sh
go install github.com/JayJamieson/steier/cmd/steier@main
```

`steier --help` lists the commands, and `steier reference` prints what a program can say.

steier is MIT licensed. The source is at [github.com/JayJamieson/steier](https://github.com/JayJamieson/steier).
