// expect: the record is created with size 443. Known gap: Math.max drops provenance, so the record does not depend on the bucket.
// coerces the known value to a plain number and its provenance is lost, so the dependency edge disappears.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
fake.lambda.Function("api", { size: Math.max(bucket.port, 80) })
