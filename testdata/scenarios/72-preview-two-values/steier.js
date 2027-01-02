// expect: two values, one question each, so 4 previews.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const fn = fake.lambda.Function("api", {})
const a = bucket.region ? "r" : "none"
const b = fn.url ? "u" : "none"
fake.dns.Record("r", { name: a, value: b })
