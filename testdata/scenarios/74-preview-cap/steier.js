// expect: three values make 8 combinations. 4 previews, and each decision past the fourth combination is a PLAIN CUT.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const fn = fake.lambda.Function("api", {})
const rec = fake.dns.Record("rec", { name: "n", value: "v" })
const a = bucket.region ? "a" : "-"
const b = fn.url ? "b" : "-"
const c = rec.fqdn ? "c" : "-"
fake.dns.Record("r", { name: a + b + c, value: "x" })
