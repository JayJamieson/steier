// expect: no cut. typeof is "string" from the schema, and arn !== null is answered from the type.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const kind = typeof bucket.arn
if (bucket.arn !== null && kind === "string") fake.dns.Record("ok", { name: "ok", value: kind })
