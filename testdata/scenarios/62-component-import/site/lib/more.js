export function Redirect(id, { to }, self) {
  self.page.Page("redirect", { title: `to ${to}` })
}
