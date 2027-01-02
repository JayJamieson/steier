// expect: E_OPTION at line 4: "2 days" is not a duration. Go parses it, at the declaration's line.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", {}, { timeouts: { create: "30m" } })
fake.s3.Bucket("logs", {}, { timeouts: { create: "2 days" } })
