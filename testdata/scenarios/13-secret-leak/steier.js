// expect: E_SECRET_LEAK (config is not a secret prop).
const fake = steier.provider("./fake")
const pw = steier.secret("db")
fake.lambda.Function("api", { config: "pw=" + pw })
