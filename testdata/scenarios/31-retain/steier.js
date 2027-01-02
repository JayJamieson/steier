// expect: assets takes retain on, a mark. logs keeps retain, so it is same, and a new bucket with both options is a create.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", {}, { retain: true })
fake.s3.Bucket("logs", {}, { retain: true })
fake.s3.Bucket("media", {}, { retain: true, protect: true })
