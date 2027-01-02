// expect: E_PROP_TYPE at line 4. The schema says arn is a string, so it is known not to fit size before apply.
const fake = steier.provider("./fake")
const b = fake.s3.Bucket("assets", { name: "assets" })
fake.lambda.Function("fn", { code: "x", size: b.arn })
