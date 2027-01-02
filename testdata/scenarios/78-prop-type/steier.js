// expect: E_PROP_TYPE at line 3: versioning takes true or false, not a string.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", { name: "assets", versioning: "yes" })
