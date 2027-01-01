// expect: redeploy with everything known. upper is a known value whose provenance (the bucket) survives
// .toUpperCase() and a template, so the record depends on the bucket. Branch decided from state, no cut.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const upper = bucket.region.toUpperCase()
if (bucket.region === "us-east-1") fake.dns.Record("east", { name: "east", value: `${upper}-1` })
