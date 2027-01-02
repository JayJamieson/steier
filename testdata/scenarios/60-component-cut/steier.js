// expect: BOOLEAN CUT at site/components.js:3, with previews; each preview then ends at a PLAIN CUT at line 4 (.slice of a pending arn).
const fake = steier.provider("./fake")
steier.provider("./site").StaticSite("blog", { fake })
