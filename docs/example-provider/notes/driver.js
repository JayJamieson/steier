// SPDX-License-Identifier: MIT

// A provider for a small notes API: POST /notes, GET /notes?tag=,
// PUT /notes/<id>, DELETE /notes/<id>, each with a bearer token.

import { request } from "steier:http";

function api(config) {
  const auth = { Authorization: { $join: ["Bearer ", config.token] } };
  return async (method, path, opts = {}) => {
    const r = await request({ method, url: config.url + path, headers: auth, response: "json", ...opts });
    if (r.status === 404 && opts.missingOk) return null;
    if (r.status < 200 || r.status > 299) throw new Error(`${method} ${path}: ${r.status} ${JSON.stringify(r.body)}`);
    return r.body;
  };
}

async function findByTag(call, tag) {
  const notes = await call("GET", "/notes", { query: { tag } });
  return notes.find((n) => n.tag === tag) ?? null;
}

export async function apply({ op, tag, config, props, prior }) {
  const call = api(config);
  const body = { title: props.title, body: props.body ?? "", tag };
  let note;
  if (op === "update") {
    note = await call("PUT", `/notes/${prior.physical}`, { body });
  } else {
    // Adopt the note an interrupted run created before it saved state.
    note = (await findByTag(call, tag)) ?? (await call("POST", "/notes", { body }));
  }
  return { physical: note.id, outputs: { id: note.id, title: note.title } };
}

export async function refresh({ tag, prior }) {
  const note = await findByTag(api(prior.config), tag);
  if (!note) return { exists: false };
  const drift = note.body === (prior.props.body ?? "") ? [] : ["body changed outside steier"];
  return { exists: true, drift, outputs: { id: note.id, title: note.title } };
}

export async function destroy({ prior }) {
  // A note that is already gone is deleted.
  await api(prior.config)("DELETE", `/notes/${prior.physical}`, { missingOk: true, response: "text" });
  return null;
}

export async function read({ config }) {
  return (await api(config)("GET", "/notes")).length;
}
