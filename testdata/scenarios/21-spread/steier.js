// expect: PLAIN CUT at line 4. Known gap: a spread of a pending object could flow as pending instead.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const ep = { ...bucket.endpoint, extra: 1 }
fake.lambda.Function("api", { config: ep.host })
