# Your first project

In this tutorial we build a steier project that creates one Slicer VM and writes a file on it that holds the VM's IP address. We then change the file, and finally delete everything the project made. Each step shows what you should see.

## Before you start

You need these things:

- Go 1.27. Check with `go version`.
- A Slicer daemon you can reach, by its unix socket path, such as `/var/run/slicer/slicer.sock`, or by its http(s) URL.
- The daemon's API token, in a file such as `~/.slicer/token`.
- A checkout of the steier repository, for the Slicer provider folder:

    ```sh
    git clone https://github.com/JayJamieson/steier
    ```

The outputs below come from a test daemon. Your hostnames, IP addresses and timings will differ.

## Install steier

Install the `steier` command:

```sh
go install github.com/JayJamieson/steier/cmd/steier@main
```

Check that your shell finds it:

```sh
steier --version
```

It prints `steier` and a version, such as `steier v0.1.1-0.20270102124042-daf0dbe94a56`. If your shell says `command not found`, add `$(go env GOPATH)/bin` to your `PATH`.

## Create the project

Make a directory and turn it into a project:

```sh
mkdir web && cd web
steier init
```

You should see:

```text
initialized project web in /home/you/web with the stage dev.
next: steier plan shows what apply would do. steier reference lists what steier.js can say.
```

`steier init` wrote three files. `steier.json` names the project and its stages. `steier.js` is the program. `.gitignore` keeps `.steier/` and `out/` out of git. The project has one stage, `dev`, and every command uses it unless you pass `--stage`.

Plan the program as `init` wrote it:

```sh
steier plan
```

It declares no resources yet, only an output that holds the stage's name:

```text
  0 change(s). outputs {"stage":"dev"}
```

## Add the Slicer provider

A provider is a folder that a program names by its path. Copy the Slicer provider into the project, changing the path to your checkout of steier:

```sh
mkdir providers
cp -r ~/steier/providers/slicer providers/slicer
```

Store the daemon's token as a secret of the `dev` stage:

```sh
steier secret set slicer_token < ~/.slicer/token
```

You should see:

```text
stored secret slicer_token for stage dev. STEIER_SECRET_SLICER_TOKEN overrides it.
```

steier keeps the value in `.steier/stages/dev/secrets.json`, which only you can read. The program never sees it.

## Declare a VM and a file

Replace the contents of `steier.js` with this program. Set `url` to your daemon's socket path or URL:

```js
const slicer = steier.provider("./providers/slicer", {
  url: "/var/run/slicer/slicer.sock",
  token: steier.secret("slicer_token"),
})

const web = slicer.vm.VM("web", { cpus: 1, ramGb: 2 })

slicer.vm.File("env", {
  vm: web.hostname,
  path: "/etc/web.env",
  content: `IP=${web.ip}\n`,
})

export const ip = web.ip
```

If your daemon has more than one host group, add `group: "<name>"` to the provider's config. Without it, apply fails with `E_SLICER_CONFIG` and lists the groups.

Plan it:

```sh
steier plan
```

You should see two creates:

```text
  +   slicer.vm.VM:web  (steier.js:6)
        {"cpus":1,"ramGb":2}
  +   slicer.vm.File:env  (steier.js:8)
        {"vm":{"$pending":"slicer.vm.VM:web.hostname"},"path":"/etc/web.env","content":{"$join":["IP=",{"$pending":"slicer.vm.VM:web.ip"},"\n"]}}
  2 change(s). outputs {"ip":{"$pending":"slicer.vm.VM:web.ip"}}
```

Each line names a resource by its key, the type and the ID you gave it, and the line of `steier.js` that declares it. `$pending` marks a value that exists only once the VM does, so the file waits for the VM. [How steier works](how-it-works.md) explains how plan handles such values.

## Apply it

Run apply:

```sh
steier apply
```

At a terminal, `apply` prints the plan again and asks before it changes anything. Answer `y`:

```text
apply these changes? [y/N] y
round 1: 1 ready, 1 waiting
  +   slicer.vm.VM:web  done
round 2: 1 ready, 0 waiting
  +   slicer.vm.File:env  done
converged in 3 round(s), 81ms. outputs {"ip":"192.168.137.2"}
```

The first round creates the VM. The second round writes the file, because the VM's IP address is now known. The third round runs the program again, finds nothing left to do, and the apply has converged.

## Look at what exists

Ask steier what the stage holds:

```sh
steier status
```

You should see both resources, with the VM's hostname:

```text
project web, stage dev (stages: dev)
2 resource(s)
  slicer.vm.File:env                       gen 2   vm-1:/etc/web.env
  slicer.vm.VM:web                         gen 1   vm-1
outputs {"ip":"192.168.137.2"}
next:
  steier plan shows what the program would change
  steier refresh --check looks for drift
  steier destroy deletes everything in this stage
```

Plan again:

```sh
steier plan
```

Nothing has changed, so there is nothing to do:

```text
  0 change(s). outputs {"ip":"192.168.137.2"}
```

## Change the file

Add a second line to the file's content in `steier.js`:

```js
  content: `IP=${web.ip}\nPORT=8080\n`,
```

Plan, and save the plan to a file:

```sh
steier plan --out plan.json
```

The plan now updates the file, marked `~`. The VM's IP address is known, so the content is plain text:

```text
  ~   slicer.vm.File:env  (steier.js:8)
        {"vm":"vm-1","path":"/etc/web.env","content":"IP=192.168.137.2\nPORT=8080\n"}
  1 change(s). outputs {"ip":"192.168.137.2"}
  saved to plan.json. steier apply --plan plan.json applies exactly this.
```

Apply the saved plan:

```sh
steier apply --plan plan.json
```

```text
round 1: 1 ready, 0 waiting
  ~   slicer.vm.File:env  done
converged in 2 round(s), 51ms. outputs {"ip":"192.168.137.2"}
```

`apply --plan` does not ask, because you approved the plan when you saved it. If the program or the state changes between the plan and the apply, the apply fails with `E_PLAN_STALE` and changes nothing.

## Destroy everything

Delete what the stage holds:

```sh
steier destroy
```

At a terminal, `destroy` lists what it will delete and asks. Answer `y`:

```text
  -   slicer.vm.File:env
  -   slicer.vm.VM:web
destroy these 2 resource(s)? [y/N] y
  -   slicer.vm.File:env  done
  -   slicer.vm.VM:web  done
destroyed
```

`steier status` now shows `0 resource(s)`, and `outputs: none, nothing is deployed`.

## Next steps

- Run the [examples](examples.md), which add commands, uploads, downloads, reads and decisions on values known only after apply.
- [Stages and secrets](stages-and-secrets.md) shows how to add a `prod` stage with its own secrets.
- [Remote providers and steier.lock](remote-providers.md) shows how to fetch the Slicer provider from GitHub instead of copying it.
- [Slicer provider](slicer.md) lists every prop of the Slicer types.
- [CLI](cli.md) lists every command and flag.
