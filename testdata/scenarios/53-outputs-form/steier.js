// expect: E_OPTION at line 3: steier.outputs takes only stage.
const fake = steier.provider("./fake")
const core = steier.outputs("../core", { stage: "dev", project: "core" })
fake.dns.Record("api", { name: core.domain, value: "x" })
