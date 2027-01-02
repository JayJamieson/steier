// expect: E_OPTION at line 3, as a physical ID is a string.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", {}, { adopt: 7 })
