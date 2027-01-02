// SPDX-License-Identifier: MIT

// The Slicer provider: microVMs, files on them, commands run on them, and
// files copied back, over the Slicer daemon's REST API.
//
// config.url is the daemon's unix socket path (starting with / or ./) or its
// http(s) URL. config.token, usually steier.secret("slicer_token"), is sent
// as a bearer token; steier resolves it in Go, so this file never sees it.

import { request } from "steier:http";
import * as fs from "steier:fs";

// steier reports an error whose name is an E_ code with that code, and a
// last line "fix: ..." as its fix.
function coded(code, message, fix) {
  return Object.assign(new Error(fix ? `${message}\nfix: ${fix}` : message), { name: code });
}

// gone is what an update throws when the VM it changes is not there. The
// plan showed an update, so the driver does not make the thing again.
const gone = (message) => coded("E_RESOURCE_GONE", message);

// The daemon waits for the VM's agent, or its userdata, before it answers.
const CREATE_WAIT = "10m0s";
const CREATE_TIMEOUT_MS = 11 * 60 * 1000;
const GIB = 1024 * 1024 * 1024;

function slicerClient(config) {
  const url = config?.url ?? "";
  if (url === "") throw coded("E_SLICER_CONFIG", "the slicer provider needs config.url: the daemon's unix socket path or http(s) URL");
  const socket = url.startsWith("/") || url.startsWith("./") ? url : undefined;
  const base = socket ? "http://slicer" : url.replace(/\/+$/, "");
  const auth = config.token ? { Authorization: { $join: ["Bearer ", config.token] } } : {};

  async function call(method, path, opts = {}) {
    return request({
      method,
      url: base + path,
      socket,
      query: opts.query,
      headers: { "User-Agent": "steier", ...auth, ...(opts.headers ?? {}) },
      body: opts.body,
      response: opts.response,
      timeout: opts.timeout,
    });
  }
  const text = (r) => (typeof r.body === "string" ? r.body : JSON.stringify(r.body)).trim();
  const failed = (what, r) => coded("E_SLICER_API", `${what}: ${r.status} ${text(r)}`);
  const ok = async (what, method, path, opts) => {
    const r = await call(method, path, opts);
    if (r.status !== 200 && r.status !== 201) throw failed(what, r);
    return r.body;
  };
  const vm = (name) => `/vm/${encodeURIComponent(name)}`;
  const fromNode = (n) => ({ hostname: n.hostname, ip: (n.ip ?? "").split("/")[0], group: n.hostgroup ?? "", tags: n.tags ?? [] });

  const c = {
    async groups() {
      const gs = await ok("list host groups", "GET", "/hostgroup", { response: "json" });
      return gs.map((g) => ({ name: g.name, cpus: g.cpus ?? 0, ramGb: Math.floor((g.ram_bytes ?? 0) / GIB), count: g.count ?? 0 }));
    },
    async listVMs(tag) {
      const nodes = await ok("list VMs", "GET", "/nodes", { query: tag ? { tag } : undefined, response: "json" });
      return (nodes ?? []).map(fromNode);
    },
    async findVM(tag) {
      return (await c.listVMs(tag)).find((v) => v.tags.includes(tag)) ?? null;
    },
    async vmNamed(hostname) {
      return (await c.listVMs()).find((v) => v.hostname === hostname) ?? null;
    },
    // The VM a row names: the one with its tag, else one at its hostname
    // that no resource of this stage tagged, as an adopted VM is. Slicer
    // reuses hostnames, so a VM another resource of the stage made there
    // is not this one.
    async vmFor({ tag, project, stage }, hostname) {
      const vms = await c.listVMs();
      const ours = `steier=${project}/${stage}/`;
      return vms.find((v) => v.tags.includes(tag))
        ?? (hostname ? vms.find((v) => v.hostname === hostname && !v.tags.some((t) => t.startsWith(ours))) : undefined)
        ?? null;
    },
    async createVM({ group, cpus, ramGb, tags, userdata }) {
      if (!group) {
        const gs = await c.groups();
        if (gs.length !== 1) throw coded("E_SLICER_CONFIG", `set config.group: the daemon has ${gs.length} host groups (${gs.map((g) => g.name).join(", ")})`);
        group = gs[0].name;
      }
      const body = { persistent: true };
      if (cpus) body.cpus = cpus;
      if (ramGb) body.ram_bytes = ramGb * GIB;
      if (tags?.length) body.tags = tags;
      if (userdata) body.userdata = userdata;
      const res = await ok("create VM", "POST", `/hostgroup/${encodeURIComponent(group)}/nodes`, {
        query: { wait: userdata ? "userdata" : "agent", timeout: CREATE_WAIT },
        body,
        response: "json",
        timeout: CREATE_TIMEOUT_MS,
      });
      return fromNode({ ...res, hostgroup: res.hostgroup || group, tags });
    },
    async deleteVM(group, hostname) {
      const r = await call("DELETE", `/hostgroup/${encodeURIComponent(group)}/nodes/${encodeURIComponent(hostname)}`, { response: "json" });
      if (r.status === 404) return;
      if (r.status !== 200) throw failed(`delete VM ${hostname}`, r);
      if (r.body?.error) throw coded("E_SLICER_API", `delete VM ${hostname}: ${r.body.error}`);
    },
    async exec(hostname, { command, uid = 0, cwd = "", env = {} }) {
      const query = { cmd: command, stdio: "text", uid: String(uid), gid: String(uid), shell: "/bin/bash", buffered: "true" };
      const vars = Object.entries(env).map(([k, v]) => ({ $join: [`${k}=`, v] }));
      if (vars.length) query.env = vars;
      if (cwd) query.cwd = cwd;
      const r = await ok(`exec on ${hostname}`, "POST", `${vm(hostname)}/exec`, { query, response: "json" });
      // Output must arrive as text: steier replaces secrets in text before
      // it reaches this VM, and could not inside base64.
      if (r.encoding && r.encoding !== "text") throw coded("E_SLICER_API", `exec on ${hostname} returned ${r.encoding} output, not text`);
      return { exitCode: r.exit_code ?? 0, stdout: r.stdout ?? "", stderr: r.stderr ?? "" };
    },
    async upload(hostname, path, body, uid = 0, mode = "") {
      const query = { path, uid: String(uid), gid: String(uid) };
      if (mode) query.permissions = mode;
      await ok(`write ${path} on ${hostname}`, "POST", `${vm(hostname)}/cp`, {
        query,
        body,
        headers: { "Content-Type": "application/octet-stream" },
        response: "text",
      });
    },
    // uploadFolder unpacks the project folder dir into path on the VM, as
    // slicer cp -r does: a tar stream in the cp API's tar mode.
    async uploadFolder(hostname, path, dir, files, uid = 0) {
      const size = files.reduce((n, f) => n + f.size, 0);
      await ok(`copy ${dir} to ${path} on ${hostname}`, "POST", `${vm(hostname)}/cp`, {
        query: { mode: "tar", path, uid: String(uid), gid: String(uid) },
        body: { tar: dir },
        headers: { "Content-Type": "application/x-tar", "X-Slicer-Unpacked-Size": String(size) },
        response: "text",
      });
    },
    async download(hostname, path, dest) {
      const get = (mode, extra) =>
        call("GET", `${vm(hostname)}/cp`, { query: { path, mode, ...extra }, headers: { Accept: "application/octet-stream" }, response: { file: dest } });
      let r = await get("cp-v1-binary", { copy_semantics: "cp-v1" });
      if (r.status === 400 && text(r).includes("invalid mode: cp-v1-binary")) r = await get("binary", {});
      if (r.status !== 200) throw failed(`copy ${path} from ${hostname}`, r);
      return r.body;
    },
    async remove(hostname, ...paths) {
      if (!(await c.listVMs()).some((v) => v.hostname === hostname)) return;
      for (const path of paths) {
        const st = await call("GET", `${vm(hostname)}/fs/stat`, { query: { path }, response: "json" });
        if (st.status === 404) continue;
        if (st.status !== 200) throw failed(`stat ${path} on ${hostname}`, st);
        await ok(`remove ${path} on ${hostname}`, "DELETE", `${vm(hostname)}/fs/remove`, { query: { path, recursive: "false" }, response: "text" });
      }
    },
    async vmExists(hostname) {
      return (await c.listVMs()).some((v) => v.hostname === hostname);
    },
  };
  return c;
}

const sha256On = async (c, hostname, path) =>
  (await c.exec(hostname, { command: `sha256sum ${JSON.stringify(path)} | cut -d' ' -f1` })).stdout.trim();

// sh quotes s for a POSIX shell.
const sh = (s) => `'${s.replaceAll("'", `'\\''`)}'`;

// folderSha256On is the hash of files under path on the VM, made as
// steier.asset hashes a folder: one line per file, in the order fs.list
// gives, of its path, a NUL and its SHA-256. It covers only those files,
// so others in path are not drift. A missing file hashes as empty, so it
// shows as drift, and a missing path gives "".
const folderSha256On = async (c, hostname, path, files) =>
  (await c.exec(hostname, {
    command: `cd ${sh(path)} && for f in ${files.map(sh).join(" ")}; do printf '%s\\000%s\\n' "$f" "$(sha256sum < "$f" | cut -d' ' -f1)"; done | sha256sum | cut -d' ' -f1`,
  })).stdout.trim();

// under joins a folder's file path to where the folder is on the VM.
const under = (path, f) => `${path.replace(/\/+$/, "")}/${f}`;

// needVM fails an update of something on a VM whose VM is gone, as the
// row recorded it, with E_RESOURCE_GONE.
async function needVM(c, { key, props, prior }) {
  if (prior && prior.props?.vm === props.vm && !(await c.vmExists(props.vm))) throw gone(`VM ${props.vm} of ${key} is gone, and what was on it with it`);
}

const types = {
  "slicer.vm.VM": {
    async apply(input) {
      const { tag, props, config, prior } = input;
      const c = slicerClient(config);
      // The VM the state has, or one an interrupted run created before it
      // could save state.
      let vm = await c.vmFor(input, prior?.physical);
      if (!vm && prior) {
        // An update. A VM at the row's hostname that another resource of
        // the stage tagged is that resource's: Slicer reused the hostname.
        const there = await c.vmNamed(prior.physical);
        if (there) {
          const owner = there.tags.find((t) => t.startsWith("steier=")).slice("steier=".length);
          throw coded("E_OWNED", `VM ${prior.physical} of ${input.key} is gone, and Slicer gave its hostname to the VM of ${owner}, which this resource does not own`,
            `steier refresh --write --stage ${input.stage} drops the row, then plan again`);
        }
        throw gone(`VM ${prior.physical} of ${input.key} is gone`);
      }
      if (!vm) {
        vm = await c.createVM({
          group: props.group ?? config.group ?? "",
          cpus: props.cpus ?? 0,
          ramGb: props.ramGb ?? 0,
          tags: [tag, ...(props.tags ?? [])],
          userdata: props.userdata ?? "",
        });
      }
      return { physical: vm.hostname, outputs: { hostname: vm.hostname, ip: vm.ip, group: vm.group } };
    },
    async destroy({ prior }) {
      await slicerClient(prior.config).deleteVM(prior.outputs.group, prior.physical);
    },
    async refresh(input) {
      const { prior } = input;
      const vm = await slicerClient(prior.config).vmFor(input, prior.physical);
      if (!vm) return { exists: false };
      const drift = [];
      if (vm.ip !== prior.outputs.ip) drift.push(`ip is ${vm.ip}, state has ${prior.outputs.ip}`);
      return { exists: true, drift, outputs: { hostname: vm.hostname, ip: vm.ip, group: vm.group } };
    },
    // A VM is adopted by its hostname. The daemon does not report cpus,
    // ramGb or userdata, which the schema marks writeOnly. group is left
    // out when it is the one a VM gets without it, as a program leaves it
    // out, and so are steier's own tags.
    async import({ config, physical }) {
      const c = slicerClient(config);
      const vm = await c.vmNamed(physical);
      if (!vm) throw coded("E_NOT_FOUND", `no VM ${physical}`);
      const props = {};
      let fallback = config.group;
      if (!fallback) {
        const gs = await c.groups();
        if (gs.length === 1) fallback = gs[0].name;
      }
      if (vm.group !== fallback) props.group = vm.group;
      const tags = vm.tags.filter((t) => !t.startsWith("steier="));
      if (tags.length) props.tags = tags;
      return { physical: vm.hostname, props, outputs: { hostname: vm.hostname, ip: vm.ip, group: vm.group } };
    },
  },

  "slicer.vm.Exec": {
    async apply(input) {
      const { props, config } = input;
      const c = slicerClient(config);
      await needVM(c, input);
      const r = await c.exec(props.vm, { command: props.run, uid: props.uid ?? 0, cwd: props.cwd ?? "", env: props.env ?? {} });
      if (r.exitCode !== 0 && !props.allowFailure) {
        throw coded("E_EXEC_FAILED", `exit ${r.exitCode}: ${(r.stderr || r.stdout).trim().slice(-800)}`);
      }
      return { physical: props.vm, outputs: { exitCode: r.exitCode, stdout: r.stdout } };
    },
    async destroy({ prior }) {
      const c = slicerClient(prior.config);
      // Observe first: a VM that is already gone has nothing to undo.
      if (prior.props.destroy && (await c.vmExists(prior.props.vm))) {
        await c.exec(prior.props.vm, { command: prior.props.destroy, uid: prior.props.uid ?? 0 });
      }
    },
    async refresh({ prior }) {
      return { exists: await slicerClient(prior.config).vmExists(prior.props.vm), drift: [] };
    },
  },

  "slicer.vm.File": {
    async apply(input) {
      const { props, config, prior } = input;
      const c = slicerClient(config);
      await needVM(c, input);
      const physical = `${props.vm}:${props.path}`;
      if (props.source && (await fs.stat(props.source.path)).isDir) {
        // A folder: its files are unpacked under path, and the row keeps
        // their names, so refresh and destroy touch only those.
        if (props.mode) throw coded("E_SLICER_FILE", `${input.key}: mode is for a file, and source ${props.source.path} is a folder`, "leave mode out: each file of a folder keeps its own permission bits");
        const files = await fs.list(props.source.path);
        const names = files.map((f) => f.path);
        await c.uploadFolder(props.vm, props.path, props.source.path, files, props.uid ?? 0);
        const left = (prior?.outputs?.files ?? []).filter((f) => !names.includes(f));
        await c.remove(props.vm, ...left.map((f) => under(props.path, f)));
        return { physical, outputs: { path: props.path, sha256: await folderSha256On(c, props.vm, props.path, names), files: names } };
      }
      const body = props.source ? { file: props.source.path } : (props.content ?? "");
      await c.upload(props.vm, props.path, body, props.uid ?? 0, props.mode ?? "0644");
      return { physical, outputs: { path: props.path, sha256: await sha256On(c, props.vm, props.path) } };
    },
    async destroy({ prior }) {
      const c = slicerClient(prior.config);
      // A folder's files go, and the folders they were in stay.
      const files = prior.outputs?.files;
      if (files) await c.remove(prior.props.vm, ...files.map((f) => under(prior.props.path, f)));
      else await c.remove(prior.props.vm, prior.props.path);
    },
    async refresh({ prior }) {
      const c = slicerClient(prior.config);
      if (!(await c.vmExists(prior.props.vm))) return { exists: false };
      const files = prior.outputs.files;
      const live = files ? await folderSha256On(c, prior.props.vm, prior.props.path, files) : await sha256On(c, prior.props.vm, prior.props.path);
      if (live === "") return { exists: false };
      return { exists: true, drift: live === prior.outputs.sha256 ? [] : [`content sha256 is ${live.slice(0, 12)}, state has ${prior.outputs.sha256.slice(0, 12)}`] };
    },
  },

  "slicer.vm.Download": {
    async apply(input) {
      const { props, config } = input;
      const c = slicerClient(config);
      await needVM(c, input);
      await c.download(props.vm, props.path, props.dest);
      const st = await fs.stat(props.dest);
      return { physical: props.dest, outputs: { dest: props.dest, sha256: await fs.sha256(props.dest), bytes: st.size } };
    },
    async destroy() {},
    async refresh({ prior }) {
      return { exists: await slicerClient(prior.config).vmExists(prior.props.vm), drift: [] };
    },
  },
};

function typeOf(name) {
  const t = types[name];
  if (!t) throw coded("E_UNKNOWN_TYPE", `the slicer provider has no type ${name}`);
  return t;
}

export async function apply(input) {
  return typeOf(input.type).apply(input);
}

export async function destroy(input) {
  await typeOf(input.type).destroy(input);
  return null;
}

export async function refresh(input) {
  return typeOf(input.type).refresh(input);
}

// import is a reserved word, so the function has another name. Only a VM
// can be adopted: what a File, Exec or Download made is not a thing the
// daemon can name.
async function importThing(input) {
  const t = typeOf(input.type);
  if (!t.import) throw coded("E_NO_IMPORT", `${input.type} cannot be adopted. Only slicer.vm.VM can, by its hostname`);
  return t.import(input);
}
export { importThing as import };

export async function read({ type, config, args }) {
  if (type === "slicer.groups.getGroup") {
    const groups = await slicerClient(config).groups();
    const g = groups.find((x) => x.name === args.name);
    if (!g) throw coded("E_NOT_FOUND", `no host group ${args.name}; there are ${groups.map((x) => x.name).join(", ")}`);
    return g;
  }
  throw coded("E_UNKNOWN_TYPE", `the slicer provider has no read ${type}`);
}
