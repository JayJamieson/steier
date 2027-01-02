// expect: assets takes old's row, so it is same with moveFrom, and its arn is known from that row. www reads it,
// so it stays same too. media is renamed from logs and changes a prop, so it moves and then updates.
const fake = steier.provider("./fake")
const assets = fake.s3.Bucket("assets", {}, { renamedFrom: "fake.s3.Bucket:old" })
fake.dns.Record("www", { name: "www", value: assets.arn })
fake.s3.Bucket("media", { name: "media" }, { renamedFrom: "fake.s3.Bucket:logs" })
