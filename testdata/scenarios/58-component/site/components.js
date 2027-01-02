export function StaticSite(id, { fake, title }, self) {
  const bucket = fake.s3.Bucket("bucket", {})
  const page = self.page.Page("page", { title: `${id}: ${title}`, bucket: bucket.arn })
  return { url: page.url, bucket: bucket.name }
}
