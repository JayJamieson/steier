// SPDX-License-Identifier: MIT

// A state store that keeps each stage's state at <url>/<project>/<stage>
// on an HTTP server with a bearer token. GET returns the document and its
// version in ETag, or 404. PUT with If-Match, or If-None-Match: * for the
// first write, stores it and answers 412 when another run wrote first.

import { request } from "steier:http";

function at({ project, stage, config }) {
  return {
    url: `${config.url}/${encodeURIComponent(project)}/${encodeURIComponent(stage)}`,
    headers: { Authorization: { $join: ["Bearer ", config.token] } },
  };
}

export async function read(input) {
  const { url, headers } = at(input);
  const r = await request({ url, headers, response: "text" });
  if (r.status === 404) return { data: null, version: null };
  if (r.status !== 200) throw new Error(`GET ${url}: ${r.status} ${r.body}`);
  return { data: r.body, version: r.headers.etag };
}

export async function write(input) {
  const { url, headers } = at(input);
  if (input.version === null) headers["If-None-Match"] = "*";
  else headers["If-Match"] = input.version;
  const r = await request({ method: "PUT", url, headers, body: input.data, response: "text" });
  if (r.status === 412) {
    const e = new Error(`PUT ${url}: the server holds a newer version`);
    e.name = "E_STATE_CONFLICT";
    throw e;
  }
  if (r.status < 200 || r.status > 299) throw new Error(`PUT ${url}: ${r.status} ${r.body}`);
  return { version: r.headers.etag };
}
