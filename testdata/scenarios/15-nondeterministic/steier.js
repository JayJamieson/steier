// expect: a fixed date is fine; Date.now() is E_NONDETERMINISTIC at line 4.
const fake = steier.provider("./fake")
const fixed = new Date(2026, 0, 1).getFullYear()
const now = Date.now()
fake.dns.Record("r", { name: "r", value: String(now + fixed) })
