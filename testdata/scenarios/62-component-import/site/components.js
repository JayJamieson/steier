import { titleOf } from "./lib/title.js"
export * from "./lib/more.js"
export function StaticSite(id, { title }, self) {
  self.page.Page("page", { title: titleOf(id, title) })
}
