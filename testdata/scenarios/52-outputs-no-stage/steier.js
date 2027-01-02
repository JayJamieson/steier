// expect: E_OPTION at line 3: the stage is always written, and the message gives both forms.
const fake = steier.provider("./fake")
const core = steier.outputs("../core")
fake.dns.Record("api", { name: core.domain, value: "x" })
