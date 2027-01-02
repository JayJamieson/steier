// expect: E_ADOPT at line 3: assets already has bucket-7. Two rows for one thing would delete it twice, so renamedFrom is the way to a new key.
const fake = steier.provider("./fake")
fake.s3.Bucket("media", {}, { adopt: "bucket-7" })
