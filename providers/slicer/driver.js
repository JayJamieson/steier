// SPDX-License-Identifier: MIT

import * as slicer from "app:slicer";

function typed(tag, message) {
  return Object.assign(new Error(message), { tag });
}

const types = {
  "slicer.vm.VM": {
    async apply({ tag, props, config }) {
      let vm = await slicer.findVM({ tag });
      if (!vm) {
        vm = await slicer.createVM({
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
      await slicer.deleteVM({ hostname: prior.physical, group: prior.outputs.group });
    },
    async refresh({ prior, tag }) {
      const vm = await slicer.findVM({ tag });
      if (!vm) return { exists: false };
      const drift = [];
      if (vm.hostname !== prior.outputs.hostname) drift.push(`hostname is ${vm.hostname}, state has ${prior.outputs.hostname}`);
      if (vm.ip !== prior.outputs.ip) drift.push(`ip is ${vm.ip}, state has ${prior.outputs.ip}`);
      return { exists: true, drift, outputs: { hostname: vm.hostname, ip: vm.ip, group: vm.group } };
    },
  },

  "slicer.vm.Exec": {
    async apply({ props }) {
      const r = await slicer.exec({ hostname: props.vm, command: props.run, uid: props.uid ?? 0, cwd: props.cwd ?? "", env: props.env ?? {} });
      if (r.exitCode !== 0 && !props.allowFailure) {
        throw typed("slicer.ExecFailed", `exit ${r.exitCode}: ${(r.stderr || r.stdout).trim().slice(-800)}`);
      }
      return { physical: props.vm, outputs: { exitCode: r.exitCode, stdout: r.stdout } };
    },
    async destroy({ prior }) {
      if (prior.props.destroy) await slicer.exec({ hostname: prior.props.vm, command: prior.props.destroy, uid: prior.props.uid ?? 0, cwd: "", env: {} });
    },
    async refresh({ prior }) {
      return { exists: await vmExists(prior.props.vm), drift: [] };
    },
  },

  "slicer.vm.File": {
    async apply({ props }) {
      const uid = props.uid ?? 0;
      const mode = props.mode ?? "0644";
      if (props.source) await slicer.copyIn({ hostname: props.vm, local: props.source.path, path: props.path, uid, mode });
      else await slicer.writeFile({ hostname: props.vm, path: props.path, content: props.content ?? "", uid, mode });
      const r = await slicer.exec({ hostname: props.vm, command: `sha256sum ${JSON.stringify(props.path)} | cut -d' ' -f1`, uid: 0, cwd: "", env: {} });
      return { physical: `${props.vm}:${props.path}`, outputs: { path: props.path, sha256: r.stdout.trim() } };
    },
    async destroy({ prior }) {
      await slicer.remove({ hostname: prior.props.vm, path: prior.props.path });
    },
    async refresh({ prior }) {
      if (!(await vmExists(prior.props.vm))) return { exists: false };
      const r = await slicer.exec({ hostname: prior.props.vm, command: `sha256sum ${JSON.stringify(prior.props.path)} | cut -d' ' -f1`, uid: 0, cwd: "", env: {} });
      const live = r.stdout.trim();
      if (r.exitCode !== 0 || live === "") return { exists: false };
      return { exists: true, drift: live === prior.outputs.sha256 ? [] : [`content sha256 is ${live.slice(0, 12)}, state has ${prior.outputs.sha256.slice(0, 12)}`] };
    },
  },

  "slicer.vm.Download": {
    async refresh({ prior }) {
      return { exists: await vmExists(prior.props.vm), drift: [] };
    },
    async apply({ props }) {
      const r = await slicer.copyOut({ hostname: props.vm, path: props.path, local: props.dest });
      return { physical: props.dest, outputs: { dest: props.dest, sha256: r.sha256, bytes: r.bytes } };
    },
    async destroy() {},
  },
};

async function vmExists(hostname) {
  return (await slicer.listVMs()).some((vm) => vm.hostname === hostname);
}

function typeOf(name) {
  const t = types[name];
  if (!t) throw typed("slicer.UnknownType", `the slicer provider has no type ${name}`);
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

export async function read({ type, args }) {
  if (type === "slicer.groups.getGroup") {
    const groups = await slicer.groups();
    const g = groups.find((x) => x.name === args.name);
    if (!g) throw typed("E_NOT_FOUND", `no host group ${args.name}; there are ${groups.map((x) => x.name).join(", ")}`);
    return g;
  }
  throw typed("slicer.UnknownRead", `the slicer provider has no read ${type}`);
}
