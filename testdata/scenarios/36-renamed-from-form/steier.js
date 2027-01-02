// expect: E_OPTION at line 3, as renamedFrom names a key of another type.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", {}, { renamedFrom: "fake.dns.Record:old" })
