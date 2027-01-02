// expect: E_PROGRAM at site/components.js:2, as a component reads no other stack: its caller passes what it needs.
const site = steier.provider("./site")
site.StaticSite("blog", {})
