// expect: E_UNKNOWN_TYPE at line 3: a type called without its service. The fix names the call.
const fake = steier.provider("./fake")
fake.Bucket("assets", {})
