export function StaticSite(id, { fake }) {
  fake.dns.Record("record", { name: id, value: "docs" })
}
