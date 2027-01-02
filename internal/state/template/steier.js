// SPDX-License-Identifier: MIT

// steier.js says what should exist, and steier apply makes it so. This one
// declares nothing yet. Name a provider by its folder, relative to this file,
// or by a GitHub folder pinned with steier lock, then declare resources with
// it:
//
//   const slicer = steier.provider("./providers/slicer", {
//     url: "/path/to/slicer.sock",
//     token: steier.secret("slicer_token"),
//     group: "vm",
//   })
//   const vm = slicer.vm.VM("hello", { cpus: 1, ramGb: 1 })
//   export const ip = vm.ip
//
// steier reference lists what a program can say.

export const stage = steier.stage
