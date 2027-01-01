// expect: PLAIN CUT at line 4 for arithmetic, and a plain cut for Math.min too (scenario 06b).
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const next = bucket.port + 1
fake.lambda.Function("api", { size: next })
