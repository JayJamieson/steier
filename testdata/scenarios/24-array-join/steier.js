// expect: the record is created with value {"$join": ["prefix:", pending arn]}, as a template would make it.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
fake.dns.Record("r", { name: "r", value: ["prefix", bucket.arn].join(":") })
