// expect: with url, a page is declared; without it a component using only the fake works, and one declaring site.page.Page is E_PROVIDER_NEEDS_CONFIG at site/components.js:5.
const fake = steier.provider("./fake")
const site = steier.provider("./site", { url: "https://site.example" })
site.StaticSite("configured", { title: "A" })
const bare = steier.provider("./site", { region: "eu" })
bare.Redirect("old", { fake, to: "new" })
bare.StaticSite("blog", { title: "B" })
