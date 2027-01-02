// expect: the key has a row, so adopt does nothing and imports nothing, though bucket-7 does not exist: same.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", { name: "assets" }, { adopt: "bucket-7" })
