// expect: PLAIN CUT at line 4: a copy of the pending tags list with a member of its own has keys known only after apply.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const env = { ...bucket.tags, extra: "1" }
fake.lambda.Function("api", { env })
