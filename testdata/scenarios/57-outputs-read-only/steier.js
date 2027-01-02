// expect: E_PROGRAM at line 4: another stack's outputs are read-only.
const fake = steier.provider("./fake")
const core = steier.outputs("../core", { stage: steier.stage })
core.domain = "other.com"
