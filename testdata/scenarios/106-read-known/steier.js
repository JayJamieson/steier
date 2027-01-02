// expect: the read runs at plan and its known result flows into the two records, then E_NO_SUCH_ATTR at line 6: a field the result neither declares nor has, as while it is pending.
const fake = steier.provider("./fake")
const found = fake.s3.findBucket({ name: "logs" })
fake.dns.Record("region", { name: "region", value: found.region })
fake.dns.Record("tag", { name: "tag", value: found.tags[0] })
fake.dns.Record("typo", { name: "typo", value: found.regoin })
