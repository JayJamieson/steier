// expect: E_OUTPUTS at line 5, after both buckets: the default export is a list, not an object of outputs.
const fake = steier.provider("./fake")
const a = fake.s3.Bucket("a", {})
const b = fake.s3.Bucket("b", {})
export default [a.arn, b.arn]
