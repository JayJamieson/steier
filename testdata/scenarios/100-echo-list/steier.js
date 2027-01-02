// expect: a's cidrs and labels echo known props, so they are known at plan: index, spread, length and a member flow with no cut. b's cidrs hold a value known after apply, so b.cidrs is pending, and its element a pending string.
const p = steier.provider("./p")
const a = p.net.Net("a", { name: "a", cidrs: ["10.0.0.0/24", "10.0.1.0/24"], labels: { env: "dev" } })
p.net.Use("first", { value: a.cidrs[0], all: [...a.cidrs, "10.0.2.0/24"], env: a.labels.env, count: a.cidrs.length })
const b = p.net.Net("b", { name: "b", cidrs: [a.id] })
p.net.Use("pending", { value: b.cidrs[0] })
