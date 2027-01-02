// expect: assets matches what is live, so it is an adoption and nothing else, with its outputs known. logs differs in versioning, so an update follows its adoption. The function's dbUrl is writeOnly: uncompared, and the program's value is taken, so only code differs. The record waits for the function's url, known after the adoption's update.
const fake = steier.provider("./fake")
const assets = fake.s3.Bucket("assets", { name: "assets" }, { adopt: "bucket-7" })
fake.s3.Bucket("logs", { name: "logs", versioning: true }, { adopt: "bucket-8" })
const fn = fake.lambda.Function("api", { code: "v2", dbUrl: steier.secret("db") }, { adopt: "fn-1" })
fake.dns.Record("api", { name: assets.arn, value: fn.url })
