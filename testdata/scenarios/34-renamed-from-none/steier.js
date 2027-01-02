// expect: neither key has a row, as in a new stage, so assets is a create and renamedFrom does nothing.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", {}, { renamedFrom: "fake.s3.Bucket:old" })
