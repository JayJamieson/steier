export function StaticSite(id, args, self) {
  return self.page.Page(id, { title: args.title ) })
}
