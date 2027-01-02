// expect: core's outputs are plain known data, so the record is complete with its value, with no cut. A branch on one decides at plan. prod of this project, read with ".", is another stack. Each name used is listed once, and zone, never touched, is not.
const fake = steier.provider("./fake")
const core = steier.outputs("../core", { stage: steier.stage })
const prod = steier.outputs(".", { stage: "prod" })
fake.dns.Record("api", { name: core.domain, value: core.ips[0] })
if (core.domain.endsWith(".com")) fake.dns.Record("www", { name: `www.${core.domain}`, value: prod.ip })
export const domain = core.domain
