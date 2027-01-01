// expect: PLAIN CUT at line 4. Known gap: ["arn", x].join(":") could flow as a $join instead.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
fake.dns.Record("r", { name: "r", value: ["prefix", bucket.arn].join(":") })
