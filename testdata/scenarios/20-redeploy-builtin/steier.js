// expect: the function is created with size 443, and depends on the bucket: Math.max keeps where the known value came from.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
fake.lambda.Function("api", { size: Math.max(bucket.port, 80) })
