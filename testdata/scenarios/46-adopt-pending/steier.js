// expect: E_OPTION at line 4: an ID known only after apply is not supported, as the plan could not import it.
const fake = steier.provider("./fake")
const b = fake.s3.Bucket("assets", {})
fake.s3.Bucket("logs", {}, { adopt: b.arn })
