export function StaticSite(id, { core }, self) {
  const page = self.page.Page("page", { title: `${id} on ${core.domain}` })
  return page.url
}
