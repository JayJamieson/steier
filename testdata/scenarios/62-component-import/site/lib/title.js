import { SEP } from "../sep.js"
export const titleOf = (id, title) => (title ? `${id}${SEP}${title}` : id)
