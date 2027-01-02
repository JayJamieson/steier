// expect: E_SECRET_OUTPUT at line 5, where the secret output is read. domain, read before it, is fine.
const fake = steier.provider("./fake")
const core = steier.outputs("../core", { stage: steier.stage })
fake.dns.Record("api", { name: core.domain, value: "x" })
fake.lambda.Function("api", { dbUrl: core.dbUrl })
