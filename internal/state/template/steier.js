// SPDX-License-Identifier: MIT

// One Slicer VM and one command on it. steier plan shows what apply would
// do; steier apply makes it so. steier reference lists what a program can say.
const slicer = steier.provider("slicer", { group: "vm" })

const vm = slicer.vm.VM("hello", { cpus: 1, ramGb: 1 })

export const greeting = slicer.vm.Exec("hello-uname", {
  vm: vm.hostname,
  run: "echo hello from $(hostname) && uname -r",
}).stdout

export const ip = vm.ip
