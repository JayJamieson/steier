// SPDX-License-Identifier: MIT

// Appended to steier.js by the end-to-end test.
const token = steier.secret("api_token")
const tokenFile = slicer.vm.File("token", { vm: vm.hostname, path: "/etc/token", content: `TOKEN=${token}\n`, mode: "0600" })
export const echoed = slicer.vm.Exec("token-cat", { vm: vm.hostname, run: "cat /etc/token" }, { dependsOn: [tokenFile] }).stdout
