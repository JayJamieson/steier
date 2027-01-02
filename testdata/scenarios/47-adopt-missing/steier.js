// expect: E_NOT_FOUND at line 3: the provider's import finds no bucket-7.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", {}, { adopt: "bucket-7" })
