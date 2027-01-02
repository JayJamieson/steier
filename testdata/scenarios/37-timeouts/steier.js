// expect: the row keeps timeouts, so a change of them alone is a mark: assets takes them on, logs keeps its own and is same. A new bucket is a create.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", {}, { timeouts: { create: "30m", delete: "1h30m" } })
fake.s3.Bucket("logs", {}, { timeouts: { delete: "10m" } })
fake.s3.Bucket("media", {}, { timeouts: { update: "90s" } })
