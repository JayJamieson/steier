// expect: a complete plan. Outputs known after apply fit props of their schema's type, an object output fits a map, and a secret handle fits a string.
const fake = steier.provider("./fake")
const b = fake.s3.Bucket("assets", { name: "assets", tags: ["a"], versioning: true })
fake.lambda.Function("fn", { code: b.endpoint.host, size: b.endpoint.port, env: b.endpoint, bucket: b.tags[0], dbUrl: steier.secret("db") })
fake.s3.Bucket("copy", { name: "copy", tags: b.tags })
