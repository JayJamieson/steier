// expect: BOOLEAN CUT at line 5 asking startsWith of the region, with a preview of each answer. Each preview answers line 6's question from its assumption, so String of it is text. endsWith with a pending operand is a plain cut in both, at line 7.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const other = fake.s3.Bucket("other", {})
if (bucket.region.startsWith("eu-")) fake.dns.Record("eu", { name: "eu", value: "yes" })
fake.dns.Record("flag", { name: "f", value: String(bucket.region.startsWith("eu-")) })
bucket.region.endsWith(other.region)
