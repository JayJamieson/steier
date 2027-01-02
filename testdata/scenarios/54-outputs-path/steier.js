// expect: E_OPTION at line 3: the path starts with ./ or ../, or is ".".
const fake = steier.provider("./fake")
const core = steier.outputs("core", { stage: "dev" })
fake.dns.Record("api", { name: core.domain, value: "x" })
