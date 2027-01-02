// expect: PLAIN CUT at line 4 (Math.min computes from the pending number).
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const capped = Math.min(bucket.port, 1024)
fake.lambda.Function("api", { size: capped })
