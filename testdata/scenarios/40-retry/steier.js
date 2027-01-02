// expect: retry takes { attempts: n } or n, and the row keeps it. assets takes it on, a mark. logs keeps 5 tries, written as a number, so it is same. One try is no option at all, so media has none.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", {}, { retry: { attempts: 3 } })
fake.s3.Bucket("logs", {}, { retry: 5 })
fake.s3.Bucket("media", {}, { retry: { attempts: 1 } })
