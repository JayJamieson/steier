// expect: dbUrl is a $join holding a $secret part. No secret value anywhere.
const fake = steier.provider("./fake")
const pw = steier.secret("db")
fake.lambda.Function("api", { dbUrl: `postgres://app:${pw}@db:5432/app` })
