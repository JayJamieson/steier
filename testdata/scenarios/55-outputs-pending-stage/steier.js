// expect: E_OPTION at line 4: a stage known only after apply is not a stage's name.
const fake = steier.provider("./fake")
const b = fake.s3.Bucket("assets", { name: "assets" })
const core = steier.outputs("../core", { stage: b.arn })
fake.dns.Record("api", { name: core.domain, value: "x" })
