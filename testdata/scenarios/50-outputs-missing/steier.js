// expect: E_OUTPUT_MISSING at line 4, where the name core lacks is read. The message lists the names it has.
const fake = steier.provider("./fake")
const core = steier.outputs("../core", { stage: "dev" })
fake.dns.Record("api", { name: core.domain, value: core.address })
