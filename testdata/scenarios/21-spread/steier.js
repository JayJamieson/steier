// expect: the function is created, with config pending on the endpoint's host: a spread of an object whose schema names its fields flows field by field.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const ep = { ...bucket.endpoint, extra: 1 }
fake.lambda.Function("api", { config: ep.host })
