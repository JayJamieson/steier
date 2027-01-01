// expect: E_SECRET_OP at line 4.
const fake = steier.provider("./fake")
const pw = steier.secret("db")
const n = pw.length
fake.lambda.Function("api", { size: n })
