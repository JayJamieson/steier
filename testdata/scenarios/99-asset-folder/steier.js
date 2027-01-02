// expect: complete. steier.asset of the folder fn is { path, hash }, the hash over its two files' paths and hashes, plain data for env and code.
const fake = steier.provider("./fake")
const code = steier.asset("./fn")
fake.lambda.Function("api", { code: code.hash, env: { code } })
