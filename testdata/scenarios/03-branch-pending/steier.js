// expect: bucket planned, BOOLEAN CUT at line 5, two previews, one with Record "prod", one with Record "other".
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
fake.lambda.Function("api", { bucket: bucket.arn })
if (bucket.region === "us-east-1") {
  fake.dns.Record("prod", { name: "prod", value: bucket.arn })
} else {
  fake.dns.Record("other", { name: "other", value: "x" })
}
