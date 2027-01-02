// expect: LOAD ERROR E_SYNTAX at steier.js:5, the line the parser meets after the call missing its ).
const fake = steier.provider("./fake")

const bucket = fake.s3.Bucket("assets", {}
const fn = fake.lambda.Function("api", { bucket: bucket.arn })
