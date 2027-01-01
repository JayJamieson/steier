// expect: E_NO_SUCH_ATTR at line 4, even though the value is never used.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const unused = bucket.arnn
