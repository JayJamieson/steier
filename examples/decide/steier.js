// SPDX-License-Identifier: MIT

// Decisions on a value known only after apply. The if on a.ip is a boolean
// cut, so plan previews both branches. The split is a plain cut, so plan stops
// there and apply plans the rest once the VM exists.
const slicer = steier.provider("slicer", { group: "vm" })
const a = slicer.vm.VM("a", {})

if (a.ip === "192.168.137.2") {
  slicer.vm.File("first", { vm: a.hostname, path: "/first", content: "the first VM in the group" })
} else {
  slicer.vm.File("later", { vm: a.hostname, path: "/later", content: "not the first" })
}

const octet = a.ip.split(".")[3]
slicer.vm.File("octet", { vm: a.hostname, path: "/octet", content: octet })
