// expect (the ideal planner): the record depends on the bucket, because port came from it. Known gap here: Math.max
// coerces the known value to a plain number and its provenance is lost, so the dependency edge disappears.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
fake.lambda.Function("api", { size: Math.max(bucket.port, 80) })
