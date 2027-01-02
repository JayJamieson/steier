export function StaticSite(id, { token }, self) {
  self.page.Page("page", { title: `token ${token}` })
}
