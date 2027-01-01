// SPDX-License-Identifier: MIT

// One Slicer VM and one command on it. Set the daemon's token first:
//   steier secret set slicer_token < ~/.slicer/token
const GROUP = "vm"
const slicer = steier.provider("../../providers/slicer", {
  url: "/home/jay/vm/slicer.sock", // the Slicer daemon's socket; change it to yours
  token: steier.secret("slicer_token"), // steier secret set slicer_token < ~/.slicer/token
  group: GROUP,
})

const vm = slicer.vm.VM("hello", { cpus: 1, ramGb: 1 })

export const greeting = slicer.vm.Exec("hello-uname", {
  vm: vm.hostname,
  run: "echo hello from $(hostname) && uname -r",
}).stdout

export const ip = vm.ip
