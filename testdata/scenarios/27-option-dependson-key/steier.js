// expect: one record in dependsOn is a dep, without a list. Then E_OPTION at line 5, as a key is not a record.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
fake.dns.Record("one", { name: "one", value: "1" }, { dependsOn: bucket })
fake.dns.Record("www", { name: "www", value: "1" }, { dependsOn: ["fake.s3.Bucket:assets"] })
