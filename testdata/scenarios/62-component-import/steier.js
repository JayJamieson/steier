// expect: the modules components.js imports are rewritten and run; Redirect, re-exported with export *, is a component too.
const site = steier.provider("./site")
site.StaticSite("blog", { title: "Blog" })
site.Redirect("old", { to: "blog" })
