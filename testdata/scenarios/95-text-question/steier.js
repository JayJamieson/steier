// expect: PLAIN CUT at line 6, where String takes the answer. startsWith of text with a pending part at line 5 is a question, and asking it cuts nothing.
const fake = steier.provider("./fake")
const bucket = fake.s3.Bucket("assets", {})
const url = `https://${bucket.arn}/`
const secure = url.startsWith("https")
fake.dns.Record("flag", { name: "f", value: String(secure) })
