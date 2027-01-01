// expect: E_SECRET_BRANCH at line 4.
const fake = steier.provider("./fake")
const pw = steier.secret("db")
if (pw) fake.dns.Record("r", { name: "r", value: "1" })
