export function StaticSite(id, { title }, self) {
  self.page.Page("page", { title })
  return self.Footer("footer", { title })
}
export function Footer(id, { title }, self) {
  return self.page.Page("page", { title: `footer of ${title}` }).url
}
