# Examples

The steier repository has three example projects in `examples/`. Each one is a directory with a `steier.json` and a `steier.js`, and each uses the Slicer provider from `providers/slicer` of the same checkout. Run them in order. `hello` is the smallest, `lab` uses most of what a program can say, and `decide` shows how a plan handles a decision it cannot make yet.

The outputs on this page come from a test daemon. Your hostnames, IP addresses and timings will differ.

## Set up an example

Each example names the provider by the path `../../providers/slicer` and the daemon by the socket path `/home/jay/vm/slicer.sock`, the author's. Do these steps in the example's directory before you plan it:

1. Change `url` in the `steier.provider` call to your daemon's socket path or URL.
2. If your daemon's host group is not called `vm`, change `GROUP` to its name.
3. Store the daemon's token for the `dev` stage:

    ```sh
    steier secret set slicer_token < ~/.slicer/token
    ```

The examples already have a `steier.json`, so they need no `steier init`. The repository's `.gitignore` keeps their `.steier/` and `out/` directories out of git. When you are done with an example, run `steier destroy` in its directory.

## hello: one VM and one command

`examples/hello` creates a VM and runs one command on it:

```js
const vm = slicer.vm.VM("hello", { cpus: 1, ramGb: 1 })

export const greeting = slicer.vm.Exec("hello-uname", {
  vm: vm.hostname,
  run: "echo hello from $(hostname) && uname -r",
}).stdout

export const ip = vm.ip
```

`slicer.vm.Exec` runs `run` on the VM once, when it is created, and again whenever its props change. Its `stdout` is an output, and the program exports it as `greeting`. Plan and apply:

```sh
cd examples/hello
steier plan
steier apply
```

The apply takes three rounds: the VM, then the command on it, then a pass that finds nothing left to do. It ends with a line such as this one, where `greeting` holds what the command printed:

```text
converged in 3 round(s), 65ms. outputs {"greeting":"...","ip":"192.168.137.4"}
```

Run `steier apply` again. It converges in one round and runs nothing, because no prop changed.

## lab: two VMs, a web page and a secret

`examples/lab` makes two VMs. nginx on the `web` VM serves a page, the `client` VM fetches the page, and steier copies the result back to `out/probe.html`. A second secret, `api_token`, reaches a file and an environment variable on the client. Set it before you apply:

```sh
cd examples/lab
steier secret set api_token
```

At a terminal, `steier secret set` asks for the value and shows it as you type it. Otherwise it reads the value from stdin.

The program uses these features:

- **A read.** `slicer.groups.getGroup({ name: GROUP })` asks the daemon about the host group at plan time, and the program sizes the VMs from the answer with `Math.min(group.ramGb, 2)`. A read's result is plain data, so the program can compute with it. Because of the read, `steier plan` needs the token for this example.
- **An asset.** `source: steier.asset("files/index.html")` uploads a project file. The asset carries the file's hash, so editing the file updates the resource.
- **An order no value expresses.** The page waits for nginx with `{ dependsOn: [nginx] }`, because no prop of the page refers to the nginx command.
- **Triggers.** The probe's `triggers: [page.sha256]` runs it again when the page changes, and the download's `triggers: [probe.stdout]` copies the result again when the probe's output changes.
- **A download.** `slicer.vm.Download` copies `/tmp/probe.html` from the client to `out/probe.html` in the project.
- **A secret in content and in an environment variable.** `steier.secret("api_token")` goes into a template string for the file's content, and into `env` for a command. The value never enters JavaScript, the state or the plan. The plan shows the handle, `{"$secret":"secret:api_token"}`.

Plan it, then apply it:

```sh
steier plan
steier apply
```

The plan shows nine creates. The apply takes six rounds. Each round runs what has become ready, as the values it waits for become known:

```text
round 1: 2 ready, 7 waiting
  +   slicer.vm.VM:client  done
  +   slicer.vm.VM:web  done
round 2: 4 ready, 3 waiting
  +   slicer.vm.Exec:web-nginx  done
  +   slicer.vm.File:client-env  done
  +   slicer.vm.Exec:client-token-check  done
  +   slicer.vm.File:client-secret  done
round 3: 1 ready, 2 waiting
  +   slicer.vm.File:web-index  done
round 4: 1 ready, 1 waiting
  +   slicer.vm.Exec:client-probe  done
round 5: 1 ready, 0 waiting
  +   slicer.vm.Download:probe-result  done
converged in 6 round(s), 251ms. outputs {"clientHost":"vm-12","served":"...","tokenCheck":"...
```

`out/probe.html` now holds the page the client fetched. Any secret value in an Exec's output appears as `***`.

Now edit `files/index.html` and plan again. The plan updates the page, then the probe, whose triggers hold the page's hash, then the download, whose triggers hold the probe's output. At apply, the download runs only if the probe printed something new. [How steier works](how-it-works.md) walks through the rounds of this example.

If you apply before you set `api_token`, the VMs and the changes that need no secret are made, and the two changes that use the secret fail. The message names the variable and the command that set it. Set the secret and apply again, and steier picks up where it stopped.

## decide: decisions on values known only after apply

`examples/decide` creates a VM, then branches on its IP address, which is unknown until the VM exists:

```js
const a = slicer.vm.VM("a", {})

if (a.ip === "192.168.137.2") {
  slicer.vm.File("first", { vm: a.hostname, path: "/first", content: "the first VM in the group" })
} else {
  slicer.vm.File("later", { vm: a.hostname, path: "/later", content: "not the first" })
}

const octet = a.ip.split(".")[3]
slicer.vm.File("octet", { vm: a.hostname, path: "/octet", content: octet })
```

Plan it:

```sh
cd examples/decide
steier plan
```

The plan cannot answer `a.ip === "192.168.137.2"`, so it previews both answers. Within each preview, `a.ip.split(".")` needs the value itself, so the plan stops there:

```text
  +   slicer.vm.VM:a  (steier.js:12)
        {}
  decision at steier.js:14:5 on a value known after apply (eq:slicer.vm.VM:a.ip:"192.168.137.2"):
    preview assuming eq:slicer.vm.VM:a.ip:"192.168.137.2" = true
      +   slicer.vm.VM:a  (steier.js:12)
            {}
      +   slicer.vm.File:first  (steier.js:15)
            {"vm":{"$pending":"slicer.vm.VM:a.hostname"},"path":"/first","content":"the first VM in the group"}
      cut at steier.js:20: .split of it. The rest is planned after apply.
    preview assuming eq:slicer.vm.VM:a.ip:"192.168.137.2" = false
      +   slicer.vm.VM:a  (steier.js:12)
            {}
      +   slicer.vm.File:later  (steier.js:17)
            {"vm":{"$pending":"slicer.vm.VM:a.hostname"},"path":"/later","content":"not the first"}
      cut at steier.js:20: .split of it. The rest is planned after apply.
```

The `if` is a boolean cut, so plan runs the rest of the program once with each answer. The `.split` is a plain cut, so plan shows what comes before it, and apply plans the rest once the VM exists. [The reference](reference.md#known-and-pending-values) lists which uses of a pending value cut, and how.

Apply it:

```sh
steier apply
```

Once the VM exists, the program runs again with its IP address known, takes one branch, and computes the last octet:

```text
round 1: 1 ready, 0 waiting
  +   slicer.vm.VM:a  done
round 2: 2 ready, 0 waiting
  +   slicer.vm.File:later  done
  +   slicer.vm.File:octet  done
converged in 3 round(s), 88ms. outputs {}
```

Here the VM got another address, so the `later` branch ran. When you approved the plan, by answering `y` at a terminal or with `steier apply --plan`, what apply does past a cut must fit a preview the plan showed. Otherwise the apply stops as `incomplete`, exits with code 3 and prints the next plan. Branch on values known at plan, such as `steier.stage` or a read, where you can, for fewer cuts.
