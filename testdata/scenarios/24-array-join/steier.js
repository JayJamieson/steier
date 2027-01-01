// expect (the ideal planner): ["arn", x].join(":") flows as a $join. Here it should fail closed with a plain cut.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
fake.dns.Record("r", { name: "r", value: ["prefix", bucket.arn].join(":") })
