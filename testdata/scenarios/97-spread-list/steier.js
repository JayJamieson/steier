// expect: complete. A copy of the pending tags list is an object known only after apply: it flows into env, a map, and out as an output, and is always there. A copy of a known list is its elements.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
export const copy = { ...bucket.tags }
export const known = { ...["a", "b"] }
fake.lambda.Function("api", { env: copy, code: copy ? "yes" : "no" })
