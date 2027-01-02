export function StaticSite(id, { fake }, self) {
  const bucket = fake.s3.Bucket("bucket", {})
  const title = bucket.region === "eu" ? "EU" : "elsewhere"
  self.page.Page("page", { title, bucket: bucket.arn.slice(4) })
}
