// expect: E_PROP_TYPE at line 5: the pending read's port is a number, and value takes a string.
const fake = steier.provider("./fake")
const b = fake.s3.Bucket("assets", { name: "assets" })
const found = fake.s3.findBucket({ name: b.arn })
fake.dns.Record("port", { name: "port", value: found.port })
