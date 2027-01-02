// expect: E_UNKNOWN_PROP at line 3, and its fix names the prop nearest the misspelt one.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", { nmae: "assets" })
