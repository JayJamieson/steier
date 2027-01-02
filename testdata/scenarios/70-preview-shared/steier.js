// expect: one question (truthy of bucket.region), so 2 previews. === "", a later ?: and !x follow from it, and each preview answers them.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
if (bucket.region) fake.dns.Record("a", { name: "a", value: "1" })
const empty = bucket.region === "" ? "empty" : "set"
const label = bucket.region ? "yes" : "no"
if (!bucket.region) fake.dns.Record("b", { name: empty, value: label })
else fake.dns.Record("c", { name: empty, value: label })
