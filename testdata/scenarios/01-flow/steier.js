// expect: create bucket, create fn with bucket={$pending: ...arn} and dep on bucket. Outputs pending. Complete.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const fn = fake.lambda.Function("api", { bucket: bucket.arn })
export const arn = fn.arn
