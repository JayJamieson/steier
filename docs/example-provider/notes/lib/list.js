// SPDX-License-Identifier: MIT

// listOf joins note ids one per line. A template joins an id that apply
// has not made yet, where Array.join would end the pass.
export const listOf = (ids) => ids.reduce((text, id) => (text ? `${text}\n${id}` : `${id}`), "");
