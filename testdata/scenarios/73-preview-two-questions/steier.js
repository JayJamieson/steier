// expect: two questions of one value, is it empty and is it "prod", so an assumption each. Empty text is not "prod", so 3 previews.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const set = bucket.region ? "set" : "empty"
const prod = bucket.region === "prod" ? "prod" : "other"
fake.dns.Record("r", { name: set, value: prod })
