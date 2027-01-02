// expect: E_RENAME at line 3, as both the old key and the new one have a row.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", {}, { renamedFrom: "fake.s3.Bucket:old" })
