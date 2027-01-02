// SPDX-License-Identifier: MIT

// listOf joins note ids one per line.
export const listOf = (ids) => ids.reduce((text, id) => (text ? `${text}\n${id}` : `${id}`), "");
