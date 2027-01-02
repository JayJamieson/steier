export function StaticSite(id, args, self) {
  const fake = steier.provider("../fake")
  fake.s3.Bucket("bucket", {})
}
