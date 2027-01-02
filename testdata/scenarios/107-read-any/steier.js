// expect: three uses, then a plain cut at line 9. A field typed any and an untyped read's result fit a prop of any type, as the plan does not know their types. A member of an untyped result is a plain cut.
const p = steier.provider("./p")
const t = p.a.Thing("t", { name: "t" })
const found = p.a.find({ id: t.id })
const raw = p.a.raw({ id: t.id })
p.a.Use("version", { text: found.version, n: found.version })
p.a.Use("raw", { text: raw, n: raw })
p.a.Use("name", { text: found.name })
p.a.Use("member", { text: raw.name })
