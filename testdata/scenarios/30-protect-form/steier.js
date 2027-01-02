// expect: E_OPTION at line 3, as protect is true or false.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", {}, { protect: "yes" })
