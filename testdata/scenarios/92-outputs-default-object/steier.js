// expect: complete. The default export's members are outputs beside the named export stage: arn pending, and name known from its echo.
const fake = steier.provider("./fake")
const a = fake.s3.Bucket("a", { name: "a" })
export const stage = steier.stage
export default { arn: a.arn, name: a.name }
