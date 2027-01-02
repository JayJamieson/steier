// SPDX-License-Identifier: MIT

// The notes provider's components. A program calls them on an instance,
// notes.Thread("launch", { ... }), and they run in the plan sandbox as
// program code, so every key they declare starts with "launch/".

import { listOf } from "./lib/list.js";

// Thread declares a note for each post and an index note that lists them.
// It returns the index note's id.
export function Thread(id, { title, posts }, notes) {
  const ids = posts.map((body, n) => notes.note.Note(`post-${n + 1}`, { title: `${title} ${n + 1}`, body }).id);
  return notes.note.Note("index", { title, body: listOf(ids) }).id;
}
