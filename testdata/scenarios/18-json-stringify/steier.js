// expect: config is a $join: JSON text with the pending arn as a part (the ideal planner lets this flow).
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
fake.lambda.Function("api", { config: JSON.stringify({ arn: bucket.arn, n: 1 }) })
