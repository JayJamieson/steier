// expect (the ideal planner): a boolean cut, since the answer depends on the pending region. Suspected silent wrong answer here.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
if (["us-east-1", "eu-west-1"].includes(bucket.region)) fake.dns.Record("known-region", { name: "k", value: "1" })
else fake.dns.Record("unknown-region", { name: "u", value: "1" })
