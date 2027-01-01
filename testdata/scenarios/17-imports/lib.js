export function shout(s) {
  if (typeof s !== "string") throw new Error("not text")
  return s.toUpperCase() + "!"
}
