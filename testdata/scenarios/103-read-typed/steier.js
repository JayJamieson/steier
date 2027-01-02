// expect: a complete plan. The read's args are known after apply, so its result is pending, typed by the schema's result: its string, number and list fields fit props of their types, an element is a pending string, and a spread of it flows field by field.
const fake = steier.provider("./fake")
const b = fake.s3.Bucket("assets", { name: "assets" })
const found = fake.s3.findBucket({ name: b.arn })
fake.dns.Record("region", { name: "region", value: found.region })
fake.dns.Record("tag", { name: "tag", value: found.tags[0] })
fake.lambda.Function("fn", { size: found.port, bucket: found.arn, env: { ...found } })
