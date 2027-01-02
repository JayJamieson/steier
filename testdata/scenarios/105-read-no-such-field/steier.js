// expect: E_NO_SUCH_ATTR at line 5, with region as the nearest field: the pending read's result declares its fields.
const fake = steier.provider("./fake")
const b = fake.s3.Bucket("assets", { name: "assets" })
const found = fake.s3.findBucket({ name: b.arn })
fake.dns.Record("region", { name: "region", value: found.regoin })
