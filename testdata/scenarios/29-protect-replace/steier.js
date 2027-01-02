// expect: logs may be replaced. assets is protected in the state, so dropping protect while changing location,
// which replaces it, is E_PROTECTED at line 5.
const fake = steier.provider("./fake")
fake.s3.Bucket("logs", { location: "us" })
fake.s3.Bucket("assets", { location: "us" })
