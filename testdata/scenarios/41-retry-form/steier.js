// expect: E_OPTION at line 3, as 51 tries is more than 50.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", {}, { retry: { attempts: 51 } })
