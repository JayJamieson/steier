// expect: one question (truthy of the read), so 2 previews. A later !== null and ?: follow from it: a read that found nothing is null.
const gh = steier.provider("./gh")
const repo = gh.repo.Repo("site", { name: "site" })
const installation = gh.app.getInstallation({ repo: repo.id })
if (installation) gh.app.Install("on", { installation: "yes" })
const found = installation !== null && installation !== undefined
gh.app.Install("label", { installation: installation ? `found ${found}` : `missing ${found}` })
