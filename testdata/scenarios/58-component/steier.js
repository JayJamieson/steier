// expect: keys blog/bucket (the fake's) and blog/page (the site's own), bucket.arn pending into the page, locations in site/components.js, and what the component returns is the output.
const fake = steier.provider("./fake")
const site = steier.provider("./site")
export const blog = site.StaticSite("blog", { fake, title: "Blog" })
