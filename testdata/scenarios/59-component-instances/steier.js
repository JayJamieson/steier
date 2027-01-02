// expect: both instances of site have its components; Footer nests under each caller (a/footer/page); docs' StaticSite is its own, declaring the fake's Record.
const fake = steier.provider("./fake")
const one = steier.provider("./site")
const two = steier.provider("./site")
export const a = one.StaticSite("a", { title: "A" })
export const b = two.StaticSite("b", { title: "B" })
steier.provider("./docs").StaticSite("manual", { fake })
