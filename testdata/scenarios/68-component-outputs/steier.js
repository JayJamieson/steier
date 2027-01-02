// expect: the component gets core's outputs whole in its args and reads only domain, as plain known data, so the page's title is known and only domain is a use. zone and ips, never read, are not pinned.
const site = steier.provider("./site")
const core = steier.outputs("../core", { stage: steier.stage })
export const blog = site.StaticSite("blog", { core })
