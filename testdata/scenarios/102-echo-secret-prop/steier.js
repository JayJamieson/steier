// expect: LOAD ERROR: an output cannot echo a secret prop, whose value is always a handle.
const p = steier.provider("./p")
p.net.Net("n", { key: steier.secret("k") })
