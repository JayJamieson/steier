// expect: E_ID_DERIVED.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
fake.dns.Record(bucket.arn, { name: "x", value: "1" })
