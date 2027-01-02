// expect: E_OPTION at line 3: timeouts name create, update and delete, not read.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", {}, { timeouts: { read: "5m" } })
