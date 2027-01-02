// expect: E_PROP_TYPE at line 6 naming config.port, a string for a number. a and b pass: pending outputs of the member's type, a read's result known after apply and an element of a list with no of fit.
const app = steier.provider("./app")
const a = app.svc.Thing("a", { tags: ["x"], config: { host: "h", port: 80, ports: [1, 2] } })
const found = app.svc.lookup({ name: a.name })
app.svc.Thing("b", { tags: [a.name, "y"], config: { host: a.name, port: a.port, extra: true }, any: [1, "two", found] })
app.svc.Thing("c", { config: { host: "h", port: "80" } })
