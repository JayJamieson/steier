// expect: E_RENAME at line 3, as neither key has a row: a mistyped old key would otherwise create a second bucket.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", {}, { renamedFrom: "fake.s3.Bucket:olde" })
