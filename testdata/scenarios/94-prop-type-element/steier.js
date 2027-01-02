// expect: E_PROP_TYPE at line 4 naming config.ports[1]: a's port is a number, but the text around it makes a string.
const app = steier.provider("./app")
const a = app.svc.Thing("a", { tags: ["x"] })
app.svc.Thing("b", { tags: ["y", a.name], config: { ports: [a.port, `${a.port}`] } })
