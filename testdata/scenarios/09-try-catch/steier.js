// expect: BOOLEAN CUT at line 5; the catch must not swallow it, so "caught" is never declared.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
try {
  if (bucket.arn === "x") fake.dns.Record("x", { name: "x", value: "1" })
} catch (e) {
  fake.dns.Record("caught", { name: "caught", value: "1" })
}
