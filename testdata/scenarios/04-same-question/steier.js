// expect: one question (truthy of bucket.region), so 2 previews, not 4. !x and x?: share it.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
if (bucket.region) fake.dns.Record("a", { name: "a", value: "1" })
const label = bucket.region ? "yes" : "no"
if (!bucket.region) fake.dns.Record("b", { name: "b", value: label })
