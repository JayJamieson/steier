// SPDX-License-Identifier: MIT

const slicer = steier.provider("./providers/slicer", { url: "__SOCKET__", token: steier.secret("slicer_token"), group: "vm" })
const vm = slicer.vm.VM("web", { cpus: 1, ramGb: 1 })

const page = slicer.vm.File("page", {
  vm: vm.hostname,
  path: "/srv/index.html",
  source: steier.asset("files/index.html"),
})

slicer.vm.File("env", { vm: vm.hostname, path: "/etc/web.env", content: `IP=${vm.ip}\n` })

slicer.vm.Download("copy", {
  vm: vm.hostname,
  path: "/srv/index.html",
  dest: "out/index.html",
  triggers: [page.sha256],
})

export const ip = vm.ip
