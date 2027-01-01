// expect: keys are site/bucket and site/cdn-record, and the && on a pending value is a boolean cut with previews.
const fake = steier.provider("./fake")
const site = steier.component("site", () => {
  const b = fake.s3.Bucket("bucket", {})
  const ok = b.region === "eu" && b.port === 443
  fake.dns.Record("cdn-record", { name: "cdn", value: ok ? "fast" : "slow" })
  return b.arn
})
export { site }
