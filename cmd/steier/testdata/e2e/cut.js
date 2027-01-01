// SPDX-License-Identifier: MIT

// Appended to steier.js by the end-to-end test: the plan stops at the
// split, so what follows is not in a plan saved before the VM exists.
const other = slicer.vm.VM("other", {})
const octet = other.ip.split(".")[3]
slicer.vm.File("octet", { vm: other.hostname, path: "/octet", content: octet })
