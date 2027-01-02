// expect: E_PROGRAM at steier.js:6: regions is not defined. The bucket declared before it is planned.
const fake = steier.provider("./fake")

const bucket = fake.s3.Bucket("assets", {})
const fn = fake.lambda.Function("api", { bucket: bucket.arn })
const zones = regions.map((region) => region + "a")
