// expect: PLAIN CUT at line 4 (.slice of a pending value).
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const short = bucket.arn.slice(0, 7)
fake.dns.Record("r", { name: "r", value: short })
