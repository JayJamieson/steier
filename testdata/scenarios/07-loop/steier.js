// expect: PLAIN CUT at line 4 (loop over a pending list).
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
for (const t of bucket.tags) fake.dns.Record(t, { name: t, value: "1" })
