// expect: E_MISSING_PROP at line 4, the declaration's first line, naming the required prop value.
const fake = steier.provider("./fake")
const b = fake.s3.Bucket("assets", { name: "assets" })
fake.dns.Record("www", {
  name: b.name,
})
