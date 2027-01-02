// expect: props unchanged, so each bucket is a mark: assets takes protect on, logs takes it off. No provider call.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", {}, { protect: true })
fake.s3.Bucket("logs", {})
