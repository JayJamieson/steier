// expect: E_RENAME at line 4, as the old key is declared after the one renamed from it.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", {}, { renamedFrom: "fake.s3.Bucket:old" })
fake.s3.Bucket("old", {})
