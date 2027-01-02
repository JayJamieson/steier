// expect: a secretOk prop that holds a secret handle is not echoed: its outputs stay pending, so no handle reaches a prop that is not secretOk. A known secretOk prop is echoed.
const p = steier.provider("./p")
const s = p.net.Net("s", { name: "s", tokens: ["plain", steier.secret("t")], auth: `Bearer ${steier.secret("t")}` })
p.net.Use("u", { value: s.tokens[0], auth: s.auth })
const k = p.net.Net("k", { name: "k", tokens: ["plain"], auth: "none" })
p.net.Use("v", { value: k.tokens[0], auth: k.auth })
