// expect: the helper in lib.js is rewritten too: PLAIN CUT inside lib.js line 3 (toUpperCase on a pending value).
import { shout } from "./lib.js"
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
fake.dns.Record("r", { name: "r", value: shout(bucket.arn) })
