export function StaticSite(id, args, self) {
  const core = steier.outputs("../core", { stage: steier.stage })
  self.page.Page("page", { title: `${id} on ${core.domain}` })
}
