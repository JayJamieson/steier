// SPDX-License-Identifier: MIT

// Two VMs: nginx serves a page from the web VM, the client fetches it, and
// the result is copied back to out/probe.html. A secret reaches a file and an
// environment variable without entering JavaScript. Set both secrets first:
//   steier secret set slicer_token < ~/.slicer/token
//   steier secret set api_token
const GROUP = "vm"

const slicer = steier.provider("../../providers/slicer", {
  url: "/home/jay/vm/slicer.sock", // the Slicer daemon's socket; change it to yours
  token: steier.secret("slicer_token"), // steier secret set slicer_token < ~/.slicer/token
  group: GROUP,
})
const group = slicer.groups.getGroup({ name: GROUP })
const size = { cpus: 1, ramGb: Math.min(group.ramGb, 2) }

const web = slicer.vm.VM("web", { ...size, tags: ["role=web"] })
const client = slicer.vm.VM("client", { ...size, cpus: 2, tags: ["role=client"] })

const nginx = slicer.vm.Exec("web-nginx", {
  vm: web.hostname,
  run: "apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq nginx && systemctl enable --now nginx",
})

const page = slicer.vm.File("web-index", {
  vm: web.hostname,
  path: "/var/www/html/index.html",
  source: steier.asset("files/index.html"),
}, { dependsOn: [nginx] })

slicer.vm.File("client-env", {
  vm: client.hostname,
  path: "/etc/lab.env",
  content: `WEB_URL=http://${web.ip}/\nWEB_HOST=${web.hostname}\n`,
})

const probe = slicer.vm.Exec("client-probe", {
  vm: client.hostname,
  run: `curl -fsS --retry 5 --retry-connrefused http://${web.ip}/ | tee /tmp/probe.html`,
  triggers: [page.sha256],
})

slicer.vm.Download("probe-result", {
  vm: client.hostname,
  path: "/tmp/probe.html",
  dest: "out/probe.html",
  triggers: [probe.stdout],
})

export const webUrl = `http://${web.ip}/`
export const clientHost = client.hostname
export const served = probe.stdout

const token = steier.secret("api_token")
slicer.vm.File("client-secret", {
  vm: client.hostname,
  path: "/etc/lab.secret",
  content: `TOKEN=${token}\n`,
  mode: "0600",
})
export const tokenCheck = slicer.vm.Exec("client-token-check", {
  vm: client.hostname,
  run: `echo "token is $API_TOKEN"; test "$(cut -d= -f2 /etc/lab.secret)" = "$API_TOKEN" && echo file matches env`,
  env: { API_TOKEN: token },
}).stdout
