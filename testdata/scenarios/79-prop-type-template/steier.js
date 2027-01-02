// expect: E_PROP_TYPE at line 5. A template around a pending number is still a string, so it cannot be size.
const fake = steier.provider("./fake")
const b = fake.s3.Bucket("assets", { name: "assets" })

fake.lambda.Function("fn", { code: "x", size: `${b.port}` })
