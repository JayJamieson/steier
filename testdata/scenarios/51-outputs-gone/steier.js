// expect: E_STACK_GONE at line 3: nothing is deployed in ../core's prod.
const fake = steier.provider("./fake")
const core = steier.outputs("../core", { stage: "prod" })
fake.dns.Record("api", { name: core.domain, value: "x" })
