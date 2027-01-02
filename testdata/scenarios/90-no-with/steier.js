// expect: E_NO_WITH at line 4, after the bucket. The fix declares another instance with the region.
const fake = steier.provider("./fake", { region: "us-east-1" })
fake.s3.Bucket("assets", {})
const west = fake.with({ region: "us-west-2" })
west.s3.Bucket("west", {})
