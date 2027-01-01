// expect (the ideal planner): a spread of a pending object flows as pending. Here: PLAIN CUT at line 4 (known gap).
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const ep = { ...bucket.endpoint, extra: 1 }
fake.lambda.Function("api", { config: ep.host })
