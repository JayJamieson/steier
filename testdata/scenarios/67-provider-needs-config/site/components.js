export function Redirect(id, { fake, to }) {
  fake.dns.Record("record", { name: id, value: to })
}
export function StaticSite(id, { title }, self) {
  self.page.Page("page", { title })
}
