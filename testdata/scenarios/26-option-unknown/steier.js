// expect: E_OPTION at line 4. timeout is no option, and the message lists the ones there are.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
fake.dns.Record("www", { name: "www", value: bucket.arn }, { timeout: "5m" })
