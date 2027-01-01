// expect: env.URL and config are $join of text and pending parts, no cut.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const url = `https://${bucket.endpoint.host}:${bucket.endpoint.port}/x`
fake.lambda.Function("api", { env: { URL: url }, config: "arn=" + bucket.arn })
