export function StaticSite(id, { fake }) {
  fake.s3.Bucket("bucket", {})
}
