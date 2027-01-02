// SPDX-License-Identifier: MIT

(() => {
  const ASSUME = JSON.parse(__ASSUME);
  const STATE = JSON.parse(__STATE);
  const nativeStringify = JSON.stringify;
  const INFO = new WeakMap();
  const isObj = (x) => (typeof x === "object" && x !== null) || typeof x === "function";
  const lab = (x) => (isObj(x) ? INFO.get(x) : undefined);

  const PROVIDERS = JSON.parse(__SCHEMA);
  const READS = JSON.parse(__READS);
  const ASSETS = JSON.parse(__ASSETS);
  const IMPORTS = JSON.parse(__IMPORTS);
  const STACKS = JSON.parse(__STACKS);
  const PROVIDER_NAMES = JSON.parse(__PROVIDER_NAMES);
  // MOUNTS maps where each provider's component modules are in the
  // sandbox to how locations name them. COMPONENTS holds each provider's
  // components.js namespace, once __steierComponents registers it.
  const MOUNTS = Object.entries(JSON.parse(__MOUNTS));
  const COMPONENTS = Object.create(null);
  const typeSchema = (full) => {
    const [provider, ...rest] = full.split(".");
    return PROVIDERS[provider]?.types?.[rest.join(".")];
  };
  const readSchema = (full) => {
    const [provider, ...rest] = full.split(".");
    return PROVIDERS[provider]?.reads?.[rest.join(".")];
  };

  function caller() {
    for (const line of new Error().stack.split("\n")) {
      const m = line.match(/([\w./-]+\.js):(\d+)(?::(\d+))?/);
      if (m && m[1] !== "__entry.js") return m;
    }
    return null;
  }
  // inComponent reports whether the code running now is a provider's
  // components.js, or a module it imports.
  const inComponent = () => { const m = caller(); return !!m && MOUNTS.some(([from]) => m[1].startsWith(from)); };

  function where() {
    for (const line of new Error().stack.split("\n")) {
      const m = line.match(/([\w./-]+\.js):(\d+)(?::(\d+))?/);
      if (m && m[1] !== "__entry.js") {
        const mount = MOUNTS.find(([from]) => m[1].startsWith(from));
        return `${mount ? mount[1] + m[1].slice(mount[0].length) : m[1]}:${m[2]}`;
      }
    }
    return "?";
  }
  // fail ends the pass at a rule the program broke. fix is the next step,
  // when this site knows one better than the code's own.
  const fail = (code, message, at, fix) => __fail(nativeStringify({ code, message, at: at ?? where(), fix }));
  // nearest is the name of names closest to name by edit distance, if one
  // is close enough to be a misspelling of it.
  function nearest(name, names) {
    const dist = (a, b) => {
      let row = Array.from({ length: b.length + 1 }, (_, j) => j);
      for (let i = 1; i <= a.length; i++) {
        const next = [i];
        for (let j = 1; j <= b.length; j++) next[j] = Math.min(row[j] + 1, next[j - 1] + 1, row[j - 1] + (a[i - 1].toLowerCase() === b[j - 1].toLowerCase() ? 0 : 1));
        row = next;
      }
      return row[b.length];
    };
    let best, bestD = Math.max(2, Math.floor(String(name).length / 3)) + 1;
    for (const n of names) { const d = dist(String(name), n); if (d < bestD) { best = n; bestD = d; } }
    return best;
  }
  // useName is the fix that names the nearest of names to name.
  const useName = (name, names, what) => { const n = nearest(name, names); return n === undefined ? undefined : `use ${n}, the ${what} nearest ${name}`; };
  const refsOf = (i) => (i.kind === "join" ? i.parts.filter((p) => p.kind).map((p) => p.ref ?? "known") : i.kind === "question" ? i.refs : [i.ref ?? i.key]);
  function cutPlain(i, why, at) {
    if (i.secret || i.kind === "secret") fail("E_SECRET_OP", `${why} on a secret handle`, at);
    __cut(nativeStringify({ kind: "plain", why, at: at ?? where(), refs: refsOf(i) }));
  }

  // A question is what a decision asks of a value known only after apply,
  // and the identity of the assumption a preview makes: { value, ask,
  // operand }. value is the value's ref. ask is truthy, eq, lt, le, gt, ge
  // or in. operand is the known value it is compared with, a sorted list
  // for in, or { $pending: ref } for another value known only after apply.
  // Every site that asks the same question shares its assumption, whatever
  // its syntax: if (x), !x and x ? a : b all ask truthy of x.
  const question = (value, ask, operand) => (operand === undefined ? { value, ask } : { value, ask, operand });
  const questionKey = (q) => `${q.ask}:${q.value}${q.operand === undefined ? "" : ":" + nativeStringify(q.operand)}`;
  const isRefOperand = (o) => isObj(o) && !Array.isArray(o) && Object.hasOwn(o, "$pending");
  const ANSWERS = new Map(ASSUME.map((a) => [a.key, a.answer]));
  // falsyOf is the one value a falsy value of i can be: "" for text, 0 for a
  // number, false for a boolean, null for anything else, which only a read
  // can be. An output is never null.
  function falsyOf(i) {
    if (i.kind === "join") return "";
    const t = i.type?.type;
    return t === "string" ? "" : t === "number" ? 0 : t === "boolean" ? false : null;
  }
  // settled is what the assumptions so far say of the value ref: is, when
  // they fix it, and not, the values they rule out.
  function settled(ref, falsy) {
    const out = { fixed: false, is: undefined, not: [] };
    const fix = (v) => { out.fixed = true; out.is = v; };
    for (const a of ASSUME) {
      const q = a.question;
      if (q.value !== ref || isRefOperand(q.operand)) continue;
      switch (q.ask) {
        case "truthy": if (a.answer) out.not.push(falsy); else fix(falsy); break;
        case "eq": if (a.answer) fix(q.operand); else out.not.push(q.operand); break;
        case "in":
          if (!a.answer) out.not.push(...q.operand);
          else if (q.operand.length === 1) fix(q.operand[0]);
          break;
      }
    }
    return out;
  }
  const COMPARE = { eq: (a, b) => a === b, lt: (a, b) => a < b, le: (a, b) => a <= b, gt: (a, b) => a > b, ge: (a, b) => a >= b };
  // TEXT_ASKS are the string methods that ask a question of text: each
  // answers true or false, so text known only after apply gives a question
  // that a decision asks, as a comparison does.
  const TEXT_ASKS = ["startsWith", "endsWith", "includes"];
  for (const m of TEXT_ASKS) COMPARE[m] = (a, b) => typeof a === "string" && String.prototype[m].call(a, b);
  // answered is the answer the assumptions so far give q, or undefined.
  function answered(q, falsy) {
    const key = questionKey(q);
    if (ANSWERS.has(key)) return ANSWERS.get(key);
    if (isRefOperand(q.operand)) return undefined;
    const s = settled(q.value, falsy);
    if (s.fixed) {
      if (q.ask === "truthy") return !!s.is;
      if (q.ask === "in") return q.operand.includes(s.is);
      return COMPARE[q.ask](s.is, q.operand);
    }
    const ruledOut = (v) => s.not.some((n) => Object.is(n, v));
    if (q.ask === "truthy" && ruledOut(falsy)) return true;
    if (q.ask === "eq" && ruledOut(q.operand)) return false;
    if (q.ask === "in" && q.operand.every(ruledOut)) return false;
    return undefined;
  }
  // ask answers q from the assumptions, or ends the pass at a boolean cut
  // that asks it.
  function ask(q, negate, refs, falsy, at) {
    const a = answered(q, falsy);
    if (a !== undefined) return a !== negate;
    __cut(nativeStringify({ kind: "boolean", key: questionKey(q), question: q, at: at ?? where(), refs }));
  }
  // isTextInfo reports whether i is text known only after apply: joined
  // around a value known after apply, or an output the schema says is a
  // string.
  const isTextInfo = (i) => i.kind === "join" || (i.kind === "pending" && i.type?.type === "string");
  // textAsk is text.m(operand) of text known only after apply, m one of
  // TEXT_ASKS: a question of it. Any other argument is a plain cut.
  function textAsk(i, m, args) {
    const o = args.length === 1 ? (lab(args[0])?.kind === "known" ? lab(args[0]).value : lab(args[0]) ? undefined : args[0]) : undefined;
    if (typeof o !== "string") return cutPlain(i, `.${m} of it`);
    return asking(question(valueRef(i), m, o), false, refsOf(i), falsyOf(i));
  }
  // asking is a decision's result as a value: a question, answered where
  // the program branches on it, or used as data once an assumption answers
  // it.
  const asking = (q, negate, refs, falsy) => make({ kind: "question", q, negate, refs, falsy });
  // asData is the boolean a question is as data, or a plain cut when no
  // assumption answers it.
  function asData(i, why) {
    const a = answered(i.q, i.falsy);
    return a === undefined ? cutPlain(i, why) : a !== i.negate;
  }
  // valueRef names the value i holds, for a question: a pending value by
  // its ref, and text joined from parts by the parts.
  function valueRef(i) {
    if (i.kind !== "join") return i.ref;
    if (i.parts.length === 1 && i.parts[0].kind === "pending") return i.parts[0].ref;
    return nativeStringify({ $join: i.parts.map((p) => (p.text !== undefined ? p.text : { $pending: p.ref ?? "known" })) });
  }
  // never reports whether i can be falsy: an object, list or map output of
  // a resource is always there.
  const alwaysThere = (i) => i.kind === "pending" && !!i.root && ["object", "list", "map"].includes(i.type?.type);
  const isPrimitive = (v) => v === null || ["string", "number", "boolean"].includes(typeof v);

  function make(info) {
    const target = info.kind === "known" && Array.isArray(info.value) ? [] : {};
    const p = new Proxy(target, handler(info));
    INFO.set(p, info);
    return p;
  }
  function wrapKnown(v, from) {
    if (v === null || v === undefined || from.length === 0) return v;
    const i = lab(v);
    if (i) return i.kind === "known" ? make({ kind: "known", value: i.value, from: [...new Set([...i.from, ...from])] }) : v;
    return make({ kind: "known", value: v, from });
  }
  const unwrapDeep = (v) => {
    const i = lab(v);
    if (i && i.kind === "known") return i.value;
    return v;
  };

  function childOf(info, k) {
    const t = info.type ?? {};
    if (t.type === "object" && t.fields && Object.hasOwn(t.fields, k)) return { kind: "pending", root: info.root, ref: `${info.ref}.${k}`, type: t.fields[k] };
    if (t.type === "list" && /^\d+$/.test(k)) return { kind: "pending", root: info.root, ref: `${info.ref}[${k}]`, type: t.of ?? {} };
    return null;
  }

  // fieldsOf is the fields of a pending object the schema describes.
  const fieldsOf = (info) => (info.kind === "pending" && info.type?.type === "object" && info.type.fields ? info.type.fields : undefined);
  const noField = (what, k, names) => fail("E_NO_SUCH_ATTR", `${what} has no field ${k}. It has ${names.join(", ")}`, undefined, useName(k, names, "field"));
  // typedResult is a read's known result, whose schema declares it an
  // object of fields: reading a field it neither declares nor has is
  // E_NO_SUCH_ATTR, as it is while the result is pending.
  function typedResult(v, t, full) {
    const f = t?.type === "object" ? t.fields : undefined;
    if (!f || !isObj(v) || Array.isArray(v)) return v;
    return new Proxy(v, {
      get(o, k) {
        if (typeof k === "string" && k !== "then" && k !== "toJSON" && !Object.hasOwn(f, k) && !Object.hasOwn(o, k) && !(k in Object.prototype)) noField(full, k, Object.keys(f));
        return Reflect.get(o, k);
      },
    });
  }

  function handler(info) {
    return {
      get(t, k) {
        if (k === "then") return undefined;
        if (info.kind === "known") {
          const v = info.value;
          if (k === Symbol.toPrimitive) return isObj(v) ? undefined : () => v;
          if (k === Symbol.iterator) {
            const it = v[Symbol.iterator];
            if (!it) return undefined;
            return function* () { for (const x of it.call(v)) yield wrapKnown(x, info.from); };
          }
          if (typeof k === "symbol") return undefined;
          const m = isObj(v) ? v[k] : Object(v)[k];
          if (typeof m === "function") return (...args) => wrapKnown(m.apply(v, args.map(unwrapDeep)), info.from);
          return wrapKnown(m, info.from);
        }
        if (k === Symbol.toPrimitive) return (hint) => (info.kind === "question" ? asData(info, `an answer known only after apply, used as a ${hint} value`) : cutPlain(info, `used as a ${hint} value`));
        if (k === Symbol.iterator) return () => cutPlain(info, "a loop or spread over it");
        if (typeof k === "symbol") return undefined;
        if (info.kind === "pending") {
          const c = childOf(info, k);
          if (c) return make(c);
          const f = fieldsOf(info);
          if (f && !(k in Object.prototype)) noField(info.ref, k, Object.keys(f));
        }
        if (TEXT_ASKS.includes(k) && isTextInfo(info) && !isSecretish(info)) return (...args) => textAsk(info, k, args);
        return cutPlain(info, `.${String(k)} of it`);
      },
      has(t, k) {
        if (info.kind === "known" && isObj(info.value)) return k in info.value;
        return cutPlain(info, `"${String(k)}" in it`);
      },
      ownKeys() {
        if (info.kind === "known" && isObj(info.value)) return Reflect.ownKeys(info.value).filter((k) => k !== "length" || !Array.isArray(info.value));
        // An object whose schema names its fields has those keys, so a
        // spread of it flows, field by field.
        const f = fieldsOf(info);
        if (f) return Object.keys(f);
        return cutPlain(info, "its keys or a spread of it");
      },
      getOwnPropertyDescriptor(t, k) {
        if (info.kind === "known" && isObj(info.value)) {
          if (!Object.hasOwn(info.value, k)) return undefined;
          return { value: wrapKnown(info.value[k], info.from), enumerable: true, configurable: true, writable: true };
        }
        const f = fieldsOf(info);
        if (f) return Object.hasOwn(f, k) ? { value: make(childOf(info, k)), enumerable: true, configurable: true, writable: true } : undefined;
        return cutPlain(info, "its keys");
      },
      set() { fail("E_PROGRAM", "a value from a resource is read-only"); },
      defineProperty() { fail("E_PROGRAM", "a value from a resource is read-only"); },
      deleteProperty() { fail("E_PROGRAM", "a value from a resource is read-only"); },
    };
  }

  const isText = (v) => typeof v === "string" || (lab(v) && (lab(v).kind === "join" || lab(v).type?.type === "string" || lab(v).kind === "secret" || typeof lab(v).value === "string"));
  function partsOf(v) {
    const i = lab(v);
    if (!i) return [{ text: String(v) }];
    if (i.kind === "question") return [{ text: String(asData(i, "a comparison on a value known after apply, in text")) }];
    if (i.kind === "join") return i.parts;
    return [i];
  }
  function join(list) {
    const parts = [];
    for (const v of list) for (const p of partsOf(v)) {
      const last = parts[parts.length - 1];
      if (p.text !== undefined && last && last.text !== undefined) last.text += p.text;
      else if (p.text !== undefined) { if (p.text !== "") parts.push({ text: p.text }); }
      else if (p.kind === "known") {
        const text = String(p.value);
        if (last && last.text !== undefined && !last.from) { parts.push({ text, from: p.from }); }
        else parts.push({ text, from: p.from });
      } else parts.push(p);
    }
    const secret = parts.some((p) => p.kind === "secret" || p.secret);
    if (parts.every((p) => p.text !== undefined)) {
      const from = [...new Set(parts.flatMap((p) => p.from ?? []))];
      return wrapKnown(parts.map((p) => p.text).join(""), from);
    }
    return make({ kind: "join", parts, secret });
  }

  const NATIVE = {
    "+": (a, b) => a + b, "-": (a, b) => a - b, "*": (a, b) => a * b, "/": (a, b) => a / b, "%": (a, b) => a % b,
    "**": (a, b) => a ** b, "===": (a, b) => a === b, "!==": (a, b) => a !== b, "==": (a, b) => a == b,
    "!=": (a, b) => a != b, "<": (a, b) => a < b, ">": (a, b) => a > b, "<=": (a, b) => a <= b, ">=": (a, b) => a >= b,
  };
  const isSecretish = (i) => i && (i.kind === "secret" || i.secret);

  const __d = {
    test(v, at) {
      const i = lab(v);
      if (!i) return v;
      if (i.kind === "known") return !!i.value;
      if (isSecretish(i)) fail("E_SECRET_BRANCH", "a branch on a secret handle", at);
      if (i.kind === "join" && i.parts.some((p) => p.text)) return true;
      if (i.kind === "question") return ask(i.q, i.negate, i.refs, i.falsy, at);
      if (i.kind === "record" || alwaysThere(i)) return true;
      return ask(question(valueRef(i), "truthy"), false, refsOf(i), falsyOf(i), at);
    },
    plain(v, at) {
      const i = lab(v);
      if (!i) return v;
      if (i.kind === "known") return i.value;
      if (isSecretish(i)) fail("E_SECRET_BRANCH", "a switch on a secret handle", at);
      return cutPlain(i, "a switch on it", at);
    },
    unary(o, v, at) {
      const i = lab(v);
      if (!i) return o === "!" ? !v : o === "-" ? -v : o === "+" ? +v : typeof v;
      if (o === "typeof") return __d.typeof(v, at);
      if (i.kind === "known") return wrapKnown(o === "!" ? !i.value : o === "-" ? -i.value : +i.value, i.from);
      if (isSecretish(i)) fail("E_SECRET_OP", `${o} on a secret handle`, at);
      if (o === "!") {
        if (i.kind === "question") return make({ ...i, negate: !i.negate });
        if (i.kind === "join" && i.parts.some((p) => p.text)) return false;
        if (i.kind === "record" || alwaysThere(i)) return false;
        return asking(question(valueRef(i), "truthy"), true, refsOf(i), falsyOf(i));
      }
      return cutPlain(i, `unary ${o}`, at);
    },
    typeof(v) {
      const i = lab(v);
      if (!i) return typeof v;
      if (i.kind === "known") return typeof i.value;
      if (i.kind === "question") return "boolean";
      if (i.kind === "join" || i.kind === "secret") return "string";
      const t = i.type?.type;
      return t === "list" || t === "map" || t === "any" ? "object" : t ?? "object";
    },
    op(o, a, b, at) {
      const ia = lab(a), ib = lab(b);
      if (!ia && !ib) return NATIVE[o](a, b);
      if ((!ia || ia.kind === "known") && (!ib || ib.kind === "known")) {
        const from = [...new Set([...(ia?.from ?? []), ...(ib?.from ?? [])])];
        if (o === "+" && (isText(a) || isText(b))) return join([a, b]);
        return wrapKnown(NATIVE[o](ia ? ia.value : a, ib ? ib.value : b), from);
      }
      if (o === "+" && (isText(a) || isText(b))) return join([a, b]);
      if (isSecretish(ia) || isSecretish(ib)) fail("E_SECRET_OP", `${o} on a secret handle`, at);
      const pend = ia && ia.kind !== "known" ? ia : ib;
      const other = unwrapDeep(pend === ia ? b : a);
      const io = lab(other);
      const equality = o === "===" || o === "!==" || o === "==" || o === "!=";
      const negate = o === "!==" || o === "!=";
      if (pend.kind === "question") {
        // q === true is q, and q === false is !q.
        if (equality && !io && typeof other === "boolean") return make({ ...pend, negate: pend.negate !== (other !== !negate) });
        return cutPlain(pend, `${o} on a comparison`, at);
      }
      const refs = [...(ia && ia.kind !== "known" ? refsOf(ia) : []), ...(ib && ib.kind !== "known" ? refsOf(ib) : [])];
      if (equality) {
        // A value missing is null, never undefined, and only a read's can
        // be missing: an output or joined text is always there.
        if (other === null || other === undefined) {
          if (pend.kind !== "pending" || pend.root || other === undefined) return negate;
        }
        if (io && io.kind !== "known") {
          if (io.kind === "question") return cutPlain(io, `${o} on a comparison`, at);
          // Two values known only after apply: the question is the same
          // whichever side each is on.
          const [x, y] = [valueRef(pend), valueRef(io)].sort();
          return asking(question(x, "eq", { $pending: y }), negate, refs, falsyOf(pend));
        }
        if (!isPrimitive(other)) return negate;
        return asking(question(valueRef(pend), "eq", other), negate, refs, falsyOf(pend));
      }
      const ORDER = { "<": "lt", "<=": "le", ">": "gt", ">=": "ge" };
      const FLIP = { lt: "gt", le: "ge", gt: "lt", ge: "le" };
      if (ORDER[o]) {
        // x < 5 and 5 > x ask the same question.
        let askOf = pend === ia ? ORDER[o] : FLIP[ORDER[o]];
        if (io && io.kind !== "known") {
          if (io.kind === "question") return cutPlain(io, `${o} on a comparison`, at);
          let [x, y] = [valueRef(pend), valueRef(io)];
          if (y < x) { [x, y] = [y, x]; askOf = FLIP[askOf]; }
          return asking(question(x, askOf, { $pending: y }), false, refs, falsyOf(pend));
        }
        if (!isPrimitive(other)) return cutPlain(pend, `${o} with an object`, at);
        return asking(question(valueRef(pend), askOf, other), false, refs, falsyOf(pend));
      }
      return cutPlain(pend, `arithmetic (${o})`, at);
    },
    // A comparison that decides && or || is the boolean it answers.
    and(a, bf, at) { const t = __d.test(a, at); return t ? bf() : lab(a)?.kind === "question" ? t : a; },
    or(a, bf, at) { const t = __d.test(a, at); return !t ? bf() : lab(a)?.kind === "question" ? t : a; },
    nullish(a, bf, at) {
      const i = lab(a);
      if (!i) return a ?? bf();
      if (i.kind === "known") return i.value === null || i.value === undefined ? bf() : a;
      return a;
    },
    tpl(strs, vals, at) {
      if (!vals.some(lab)) { let s = strs[0]; for (let k = 0; k < vals.length; k++) s += String(vals[k]) + strs[k + 1]; return s; }
      const list = [strs[0]];
      for (let k = 0; k < vals.length; k++) list.push(vals[k], strs[k + 1]);
      return join(list);
    },
    // copy is { ...v }. A copy of a list, a map or an object whose fields
    // the schema does not name, known only after apply, is an object known
    // only after apply, with the same ref.
    copy(v) {
      const i = lab(v);
      if (i && i.kind === "pending" && !fieldsOf(i) && [undefined, "list", "map", "object"].includes(i.type?.type)) {
        return make({ kind: "pending", root: i.root, ref: i.ref, type: { type: "object" } });
      }
      return { ...v };
    },
    stringify(v, replacer, space) {
      if (!hasLabel(v)) return nativeStringify(v, replacer, space);
      const out = [];
      const w = (x) => {
        const i = lab(x);
        if (i && i.kind === "known") return w(i.value);
        if (i && i.kind === "question") { out.push(nativeStringify(asData(i, "JSON.stringify of a comparison"))); return; }
        if (i) { out.push(x); return; }
        if (Array.isArray(x)) { out.push("["); x.forEach((e, n) => { if (n) out.push(","); w(e === undefined ? null : e); }); out.push("]"); return; }
        if (isObj(x)) {
          out.push("{"); let first = true;
          for (const k of Object.keys(x)) { if (x[k] === undefined) continue; if (!first) out.push(","); first = false; out.push(nativeStringify(k) + ":"); w(x[k]); }
          out.push("}"); return;
        }
        out.push(nativeStringify(x));
      };
      w(v);
      return join(out.map((p) => (typeof p === "string" ? p : p)));
    },
  };
  function hasLabel(v, seen = new Set()) {
    if (lab(v)) return true;
    if (!isObj(v) || seen.has(v)) return false;
    seen.add(v);
    return Object.keys(v).some((k) => hasLabel(v[k], seen));
  }
  function hasSecret(v) {
    const i = lab(v);
    if (i) return isSecretish(i) || (i.kind === "join" && i.parts.some((p) => p.kind === "secret"));
    if (!isObj(v)) return false;
    return Object.keys(v).some((k) => hasSecret(v[k]));
  }

  function ser(v, deps) {
    const i = lab(v);
    if (i) {
      switch (i.kind) {
        case "record": deps.add(i.key); return { $record: i.key };
        case "pending": if (i.root) deps.add(i.root); return { $pending: i.ref };
        case "secret": return { $secret: i.ref };
        case "known": for (const f of i.from) deps.add(f); return ser(i.value, deps);
        case "question": return asData(i, "a comparison on a value known after apply, passed as data");
        case "join":
          return { $join: i.parts.map((p) => {
            if (p.text !== undefined) { for (const f of p.from ?? []) deps.add(f); return p.text; }
            return ser(make(p), deps);
          }) };
      }
    }
    if (Array.isArray(v)) return v.map((x) => ser(x, deps));
    if (isObj(v) && typeof v !== "function") {
      const o = {};
      for (const k of Object.keys(v)) { if (v[k] !== undefined && typeof v[k] !== "function") o[k] = ser(v[k], deps); }
      return o;
    }
    return v;
  }

  // readOptions reads a declaration's third argument, in the only forms it
  // takes. dependsOn becomes deps; the rest travels to Go as options.
  const OPTION_NAMES = ["dependsOn", "protect", "retain", "renamedFrom", "timeouts", "retry", "adopt"];
  const OPERATIONS = ["create", "update", "delete"];
  const plainObject = (v) => !lab(v) && typeof v === "object" && v !== null && !Array.isArray(v);
  function readOptions(type, key, o, deps) {
    const out = {};
    if (o === undefined || o === null) return out;
    if (lab(o) || typeof o !== "object" || Array.isArray(o)) fail("E_OPTION", `the options of ${key} are an object, such as { dependsOn: [other] }`);
    for (const k of Object.keys(o)) {
      if (!OPTION_NAMES.includes(k)) fail("E_OPTION", `${type} has no option ${k}. The options are ${OPTION_NAMES.join(", ")}`);
      const v = o[k];
      if (v === undefined) continue;
      switch (k) {
        case "dependsOn": {
          const list = lab(v)?.kind === "record" ? [v] : v;
          if (!Array.isArray(list) || list.some((r) => lab(r)?.kind !== "record")) {
            fail("E_OPTION", `dependsOn of ${key} takes what resource calls returned, one or a list. Not a key or an output`);
          }
          for (const r of list) deps.add(lab(r).key);
          break;
        }
        case "protect":
        case "retain":
          if (typeof v !== "boolean") fail("E_OPTION", `${k} of ${key} is true or false, known before apply`);
          if (v) out[k] = true;
          break;
        case "renamedFrom":
          if (typeof v !== "string" || !v.startsWith(`${type}:`) || v === `${type}:` || v === key) {
            fail("E_OPTION", `renamedFrom of ${key} is the key it had before, a literal string such as "${type}:old"`);
          }
          out[k] = v;
          break;
        case "timeouts": {
          // Go parses each duration, where the schema's are parsed too.
          const form = `timeouts of ${key} are { create, update, delete }, each a duration such as "30m" or "1h30m"`;
          if (!plainObject(v)) fail("E_OPTION", form);
          const t = {};
          for (const op of Object.keys(v)) {
            if (!OPERATIONS.includes(op) || (v[op] !== undefined && typeof v[op] !== "string")) fail("E_OPTION", form);
          }
          for (const op of OPERATIONS) if (v[op] !== undefined) t[op] = v[op];
          if (Object.keys(t).length > 0) out[k] = t;
          break;
        }
        case "retry": {
          // { attempts: n } or n: tries, the first one included.
          const n = plainObject(v) && Object.keys(v).every((x) => x === "attempts") ? v.attempts : v;
          if (!Number.isInteger(n) || n < 1 || n > 50) fail("E_OPTION", `retry of ${key} is { attempts: n } or n, a whole number of tries from 1 to 50`);
          if (n > 1) out[k] = { attempts: n };
          break;
        }
        case "adopt": {
          // An ID known only after apply is not supported: the plan could
          // not import it, so could not show what the adoption changes.
          const i = lab(v);
          if (i && i.kind !== "known") fail("E_OPTION", `adopt of ${key} is a physical ID known before apply, not a value known only after it`);
          const id = i ? i.value : v;
          if (typeof id !== "string" || id === "") fail("E_OPTION", `adopt of ${key} is the physical ID of the thing to take over, a string`);
          out[k] = id;
          break;
        }
      }
    }
    return out;
  }
  // marked reports whether an option the row records differs from the
  // program's, so a declaration that is otherwise the same is a mark.
  const marked = (opts, row) =>
    !!opts.protect !== !!row.protect || !!opts.retain !== !!row.retain ||
    nativeStringify(opts.timeouts ?? {}) !== nativeStringify(row.timeouts ?? {}) ||
    (opts.retry?.attempts ?? 0) !== (row.attempts ?? 0);

  // orderLike puts v's keys in the order of like's, so what an import
  // found compares as text with what the program declares.
  function orderLike(v, like) {
    if (Array.isArray(v)) return v.map((x, n) => orderLike(x, Array.isArray(like) ? like[n] : undefined));
    if (!isObj(v)) return v;
    const out = {};
    const shape = isObj(like) && !Array.isArray(like) ? like : {};
    for (const k of Object.keys(shape)) if (Object.hasOwn(v, k)) out[k] = orderLike(v[k], shape[k]);
    for (const k of Object.keys(v)) if (!Object.hasOwn(out, k)) out[k] = orderLike(v[k], undefined);
    return out;
  }

  // kindOf is the field type v is known to have at plan, or undefined when
  // it is not known before apply. Text joined around a value known only
  // after apply is a string, and a comparison is a boolean. An output's
  // type is its schema's, and so is a read's result's when its schema
  // declares one. Otherwise a read's result may be anything, as may a part
  // typed any, and a secret handle fits any type, since no VM sees its
  // value.
  function kindOf(v) {
    const i = lab(v);
    if (i) {
      if (i.kind === "known") return kindOf(i.value);
      if (i.kind === "join") return "string";
      if (i.kind === "question") return "boolean";
      if (i.kind === "pending" && i.type?.type !== "any") return i.type?.type;
      return undefined;
    }
    if (v === null) return "null";
    if (Array.isArray(v)) return "list";
    if (typeof v === "object") return "object";
    return typeof v;
  }
  // A map and an object are both a JSON object.
  const objectKinds = ["map", "object"];
  const fits = (want, got) => want === "any" || got === undefined || got === want || (objectKinds.includes(want) && objectKinds.includes(got));
  const described = { string: "a string", number: "a number", boolean: "true or false", list: "a list", map: "an object", object: "an object" };
  const givenAs = { ...described, null: "null", function: "a function", symbol: "a symbol", bigint: "a bigint" };
  // checkType ends the pass when the prop of type at path, such as tags[1]
  // or config.port, is given a value known not to fit its schema field ps.
  // It checks each element of a list whose field has an of, and each
  // member of an object whose field has fields, as far as they are known.
  function checkType(type, path, ps, v) {
    if (!ps.type) return;
    const got = kindOf(v);
    const i = lab(v);
    if (!fits(ps.type, got)) {
      const given = i?.kind === "pending" ? `${i.ref}, ${givenAs[got] ?? got} known after apply` : givenAs[got] ?? got;
      const fix = i?.kind === "join"
        ? `pass ${described[ps.type]}. A template or a + with text makes a string, also around a value known after apply`
        : got === "null" && !path.endsWith("]") ? `pass ${described[ps.type]}, or leave ${path} out` : `pass ${described[ps.type]}`;
      fail("E_PROP_TYPE", `${type}.${path} takes ${described[ps.type]}, and it is given ${given}`, undefined, fix);
    }
    const known = i ? (i.kind === "known" ? i.value : undefined) : v;
    if (ps.type === "list" && ps.of && Array.isArray(known)) {
      known.forEach((x, n) => checkType(type, `${path}[${n}]`, ps.of, x));
    }
    if (ps.type === "object" && ps.fields && isObj(known) && !Array.isArray(known)) {
      for (const k of Object.keys(known)) {
        if (Object.hasOwn(ps.fields, k) && known[k] !== undefined) checkType(type, `${path}.${k}`, ps.fields[k], known[k]);
      }
    }
  }

  // echoable is whether a prop's value, as declared, is known at plan and
  // holds no secret handle, so an output that echoes it is known too. A
  // secretOk prop's handle stays out of the output.
  const echoable = (v) => v !== undefined && v !== null && !/"\$(pending|secret|record|join)"/.test(nativeStringify(v));

  const declared = new Set();
  // renamed maps each renamedFrom key to the key that took it.
  const renamed = new Map();
  let prefix = "";
  function declare(inst, type, id, props, options) {
    const idInfo = lab(id);
    if (idInfo || typeof id !== "string") fail("E_ID_DERIVED", `the ID of ${type} is built from a resource output`);
    const schema = typeSchema(type);
    const key = `${type}:${prefix}${id}`;
    if (declared.has(key)) fail("E_DUPLICATE_KEY", `${key} is declared twice`);
    if (renamed.has(key)) fail("E_RENAME", `${key} is declared, and ${renamed.get(key)} says it was renamed from it`);
    declared.add(key);
    props = props ?? {};
    for (const k of Object.keys(props)) {
      const ps = schema.props[k];
      if (!ps) fail("E_UNKNOWN_PROP", `${type} has no prop ${k}. It has ${Object.keys(schema.props).join(", ")}`, undefined, useName(k, Object.keys(schema.props), "prop"));
      const sec = hasSecret(props[k]);
      if (ps.secret && !sec && props[k] !== undefined) fail("E_SECRET_LITERAL", `${type}.${k} takes a secret handle, not a literal`);
      if (!ps.secret && !ps.secretOk && sec) fail("E_SECRET_LEAK", `${type}.${k} is not a secret prop`);
      if (props[k] !== undefined) checkType(type, k, ps, props[k]);
    }
    // A prop given undefined is left out, as it is from the row.
    const missing = Object.keys(schema.props).filter((k) => schema.props[k].required && props[k] === undefined);
    if (missing.length) {
      fail("E_MISSING_PROP", `${type} needs ${missing.length > 1 ? "the props" : "the prop"} ${missing.join(", ")}`, undefined, `add ${missing.join(", ")}`);
    }
    const deps = new Set();
    const sprops = ser(props, deps);
    const opts = readOptions(type, key, options, deps);
    deps.delete(key);
    const sconfig = ser(inst.config, deps);
    let row = STATE[key];
    let moveFrom;
    const from = opts.renamedFrom;
    if (from) {
      if (declared.has(from)) fail("E_RENAME", `${key} says it was renamed from ${from}, which is still declared`);
      if (renamed.has(from)) fail("E_RENAME", `${key} and ${renamed.get(from)} both say they were renamed from ${from}`);
      renamed.set(from, key);
      const old = STATE[from];
      if (row && old) fail("E_RENAME", `${key} says it was renamed from ${from}, but both have a row. Take renamedFrom off, and apply deletes the old one as the program no longer declares it`);
      if (!row && old) { row = old; moveFrom = from; }
    }
    // adopt plans against what is live, as if it were the row. A key that
    // has a row ignores it.
    let adoption;
    if (opts.adopt !== undefined && !row) {
      for (const [k, r] of Object.entries(STATE)) {
        if (r.type === type && r.physical === opts.adopt) fail("E_ADOPT", `${key} adopts ${opts.adopt}, which ${k} already has. To give it a new key, use renamedFrom: "${k}"`);
      }
      if (nativeStringify(sconfig).includes('"$pending"')) {
        __cut(nativeStringify({ kind: "plain", why: `adopt of ${key} needs its provider's config, known only after apply`, at: where(), refs: [...deps].sort() }));
      }
      const lookup = nativeStringify([type, key, sconfig, opts.adopt]);
      if (!Object.hasOwn(IMPORTS, lookup)) {
        __cut(nativeStringify({ kind: "import", at: where(), import: { type, provider: inst.name, key, config: sconfig, physical: opts.adopt, lookup } }));
      }
      const imp = IMPORTS[lookup];
      if (imp.error) fail(imp.error.code, imp.error.message);
      // The platform never gives a writeOnly prop back: the adoption takes
      // the program's value and does not compare it.
      const live = orderLike(imp.props ?? {}, sprops);
      const uncompared = [];
      for (const [k, ps] of Object.entries(schema.props)) {
        if (!ps.writeOnly) continue;
        delete live[k];
        if (Object.hasOwn(sprops, k)) { live[k] = sprops[k]; uncompared.push(k); }
      }
      row = { props: live, config: sconfig, outputs: imp.outputs ?? {} };
      adoption = { physical: imp.physical, props: live, outputs: row.outputs, uncompared: uncompared.length ? uncompared : undefined };
    }
    const text = nativeStringify(sprops);
    const resolved = !text.includes('"$pending"');
    const differs = (k) => nativeStringify(row.props[k]) !== nativeStringify(sprops[k]);
    const propNames = [...new Set([...Object.keys(sprops), ...Object.keys(row?.props ?? {})])];
    let action;
    if (!row) action = "create";
    else if (resolved && text === nativeStringify(row.props) && nativeStringify(sconfig) === nativeStringify(row.config ?? {})) action = "same";
    else if (propNames.some((k) => schema.props[k]?.replace && differs(k))) action = "replace";
    else action = "update";
    // The row's protect holds until a deploy records it off, so taking it
    // off and replacing in one plan still fails.
    if (action === "replace" && (opts.protect || row.protect)) {
      const why = propNames.filter((k) => schema.props[k]?.replace && differs(k)).join(", ");
      fail("E_PROTECTED", `${key} is protected, and a change of ${why} replaces it. Take protect off in a deploy of its own first`);
    }
    // An adoption records the options with the row.
    if (action === "same" && !adoption && marked(opts, row)) action = "mark";
    __emit(nativeStringify({ key, type, provider: inst.name, config: sconfig, action, props: sprops, deps: [...deps].sort(), options: opts, stateful: !!schema.stateful, moveFrom, adopt: adoption, at: where() }));
    const cache = Object.create(null);
    const rec = new Proxy({}, {
      get(t, k) {
        if (typeof k === "symbol" || k === "then") return undefined;
        const os = schema.outputs[k];
        if (!os) {
          const names = Object.keys(schema.outputs);
          fail("E_NO_SUCH_ATTR", `${type} has no output ${k}. It has ${names.join(", ")}`, undefined, useName(k, names, "output"));
        }
        if (!(k in cache)) {
          let v;
          if (action === "same" || (action === "update" && os.stable)) v = wrapKnown(row.outputs[k], [key]);
          else if (os.echo && echoable(sprops[os.echo])) v = wrapKnown(sprops[os.echo], [key]);
          else v = make({ kind: "pending", root: key, ref: `${key}.${k}`, type: os });
          cache[k] = v;
        }
        return cache[k];
      },
      ownKeys() { return Object.keys(schema.outputs); },
      getOwnPropertyDescriptor(t, k) { return Object.hasOwn(schema.outputs, k) ? { value: this.get(t, k), enumerable: true, configurable: true } : undefined; },
    });
    INFO.set(rec, { kind: "record", key });
    return rec;
  }

  function provider(name, config) {
    if (!Object.hasOwn(PROVIDERS, name)) fail("E_UNKNOWN_PROVIDER", `no provider ${name}. There are ${Object.keys(PROVIDERS).sort().join(", ")}`);
    const sc = PROVIDERS[name];
    if (config !== undefined && Object.keys(sc.types ?? {}).length === 0 && Object.keys(sc.reads ?? {}).length === 0) {
      fail("E_PROVIDER_NO_CONFIG", `provider ${name} offers only components, and takes no config. Call steier.provider with its source alone`);
    }
    const inst = { name, config: config ?? {} };
    const fields = sc.config ?? {};
    // Without a field it requires, the instance offers only its components.
    const needs = (full) => {
      const missing = Object.keys(fields).filter((k) => fields[k].required && inst.config[k] === undefined);
      if (missing.length) fail("E_PROVIDER_NEEDS_CONFIG", `${full} needs config ${missing.join(", ")} of provider ${name}, which steier.provider was not given`);
    };
    for (const k of Object.keys(inst.config)) {
      const f = fields[k];
      if (!f) fail("E_UNKNOWN_PROP", `provider ${name} has no config ${k}. It has ${Object.keys(fields).join(", ") || "none"}`, undefined, useName(k, Object.keys(fields), "config key"));
      const sec = hasSecret(inst.config[k]);
      if (f.secret && !sec && inst.config[k] !== undefined) fail("E_SECRET_LITERAL", `config ${k} of provider ${name} takes a secret handle, not a literal`);
      if (!f.secret && !f.secretOk && sec) fail("E_SECRET_LEAK", `config ${k} of provider ${name} is not a secret field`);
    }
    const self = new Proxy({}, {
      get(t, svc) {
        if (typeof svc === "symbol") return undefined;
        const comps = COMPONENTS[name];
        if (comps && Object.hasOwn(comps, svc)) return component(self, name, svc, comps[svc]);
        // A service is not called, so calling one names what can be.
        return new Proxy(function () {}, {
          apply(t2, self2, args) {
            // An instance's config is fixed where steier.provider makes it.
            if (svc === "with") {
              const arg = args[0];
              const given = plainObject(arg) && Object.keys(arg).length
                ? Object.keys(arg).map((k) => `${k}: ${hasLabel(arg[k]) ? "..." : nativeStringify(arg[k]) ?? "..."}`).join(", ")
                : "the config that differs";
              fail("E_NO_WITH", `${name}.with(...) makes no instance: an instance's config is what its steier.provider call gives it`, undefined,
                `declare another instance with that config: call steier.provider again with ${name}'s source and { ...its config, ${given} }`);
            }
            const has = Object.keys(comps ?? {});
            // A type called without its service is the likeliest slip.
            const full = [...Object.keys(sc.types ?? {}), ...Object.keys(sc.reads ?? {})].find((t) => t.endsWith(`.${svc}`));
            fail("E_UNKNOWN_TYPE", `${name} has no type, read or component ${svc}. A type is called as ${name}.<service>.<Type>(...)${has.length ? `, and its components are ${has.join(", ")}` : ""}`, undefined,
              full ? `call it as ${name}.${full}(...)` : useName(svc, has, "component"));
          },
          get(t2, typeName) {
            if (typeof typeName === "symbol") return undefined;
            const full = `${name}.${svc}.${typeName}`;
            if (typeSchema(full)) return (id, props, options) => { needs(full); return declare(inst, full, id, props, options); };
            const rs = readSchema(full);
            if (rs) return (args) => {
              needs(full);
              // Secret handles in the config or args pass to the provider,
              // which resolves them. Only a pending value defers the read.
              const sconfig = ser(inst.config, new Set());
              const sargs = ser(args ?? {}, new Set());
              if (nativeStringify([sconfig, sargs]).includes('"$pending"')) return make({ kind: "pending", ref: `read:${full}(${nativeStringify(sargs)})`, type: rs.result ?? {} });
              const rk = nativeStringify([full, sconfig, sargs]);
              if (Object.hasOwn(READS, rk)) {
                const r = READS[rk];
                if (r.error) fail(r.error.code, r.error.message);
                return typedResult(r.value, rs.result, full);
              }
              __cut(nativeStringify({ kind: "read", at: where(), read: { type: full, provider: name, config: sconfig, args: sargs, key: rk } }));
            };
            const all = [...Object.keys(sc.types ?? {}), ...Object.keys(sc.reads ?? {})];
            const near = nearest(`${svc}.${typeName}`, all);
            fail("E_UNKNOWN_TYPE", `${name} has no ${svc}.${typeName}`, undefined, near ? `call ${name}.${near}(...)` : undefined);
          },
        });
      },
    });
    return self;
  }

  // component is the component fn of provider name, called on the
  // instance self: fn(id, args, self) runs inside steier.component(id).
  function component(self, name, comp, fn) {
    return (id, args, ...rest) => {
      if (rest.length > 0) fail("E_PROGRAM", `${name}.${comp} takes an ID and one object of arguments`);
      if (lab(id)) fail("E_ID_DERIVED", `the ID of ${name}.${comp} is built from a resource output`);
      if (typeof id !== "string" || id === "") fail("E_PROGRAM", `the ID of ${name}.${comp} is a string, such as "blog"`);
      return scoped(id, () => fn(id, args ?? {}, self));
    };
  }

  // __steierComponents registers what a provider's components.js exports.
  // Each export is a component.
  globalThis.__steierComponents = (name, ns, file) => {
    for (const k of Object.keys(ns)) {
      if (typeof ns[k] !== "function") fail("E_PROVIDER_LOAD", `${k} of provider ${name} is not a function. Every export of components.js is a component`, file);
    }
    COMPONENTS[name] = ns;
  };

  function scoped(id, fn) { const old = prefix; prefix = `${old}${id}/`; try { return fn(); } finally { prefix = old; } }

  function asset(path) {
    path = String(path);
    if (Object.hasOwn(ASSETS, path)) {
      const a = ASSETS[path];
      if (a.error) fail(a.error.code, a.error.message);
      return { path, hash: a.hash };
    }
    __cut(nativeStringify({ kind: "asset", at: where(), path }));
  }

  // outputs is steier.outputs: another stack's outputs as of its last
  // apply, which Go reads off the owner goroutine, as it serves a read.
  // They are plain data. Each name the program touches is a use, which the
  // plan pins.
  function outputs(path, options) {
    // A component's path would resolve against whichever project calls it,
    // so a fetched provider could read any stack near its caller.
    if (inComponent()) fail("E_PROGRAM", "a provider's components read no other stack. Pass what a component needs from steier.outputs in its arguments");
    const form = 'such as steier.outputs("../core", { stage: steier.stage })';
    if (lab(path) || typeof path !== "string" || !(path === "." || path.startsWith("./") || path.startsWith("../"))) {
      fail("E_OPTION", `the path of steier.outputs is another project's directory from this one's, starting with ./ or ../, or "." for this project, ${form}`);
    }
    const needStage = `steier.outputs("${path}") needs its stage: { stage: steier.stage } for the stage being planned, or a stage's name, such as { stage: "prod" }`;
    if (options === undefined || options === null) fail("E_OPTION", needStage);
    if (!plainObject(options)) fail("E_OPTION", `the options of steier.outputs are { stage }, ${form}`);
    for (const k of Object.keys(options)) if (k !== "stage") fail("E_OPTION", `steier.outputs has no option ${k}. It takes only stage`);
    let stage = options.stage;
    if (lab(stage)?.kind === "known") stage = lab(stage).value;
    if (stage === undefined) fail("E_OPTION", needStage);
    if (lab(stage) || typeof stage !== "string" || stage === "") {
      fail("E_OPTION", `the stage of steier.outputs("${path}") is a stage's name known before apply, such as steier.stage or "prod"`);
    }
    const key = `${path}@${stage}`;
    if (!Object.hasOwn(STACKS, key)) __cut(nativeStringify({ kind: "stack", at: where(), stack: { path, stage, key } }));
    const s = STACKS[key];
    if (s.error) fail(s.error.code, s.error.message);
    const out = s.outputs ?? {};
    const names = Object.keys(out);
    const use = (k) => __use(nativeStringify({ stack: key, output: k }));
    const cache = Object.create(null);
    function value(k) {
      if (!Object.hasOwn(out, k)) fail("E_OUTPUT_MISSING", `${key} has no output ${k}. ${names.length ? `It has ${names.join(", ")}` : "It exports none"}`, undefined, useName(k, names, "output"));
      if (nativeStringify(out[k]).includes('"$secret"')) {
        fail("E_SECRET_OUTPUT", `output ${k} of ${key} holds a secret handle, and steier does not pass secrets between stacks. Set the secret in this stack too, and use steier.secret`);
      }
      use(k);
      return JSON.parse(nativeStringify(out[k]));
    }
    const readOnly = () => fail("E_PROGRAM", `the outputs of ${key} are read-only`);
    return new Proxy({}, {
      get(t, k) {
        if (typeof k === "symbol" || k === "then") return undefined;
        if (!(k in cache)) cache[k] = value(k);
        return cache[k];
      },
      has(t, k) {
        if (typeof k !== "string") return false;
        use(k);
        return Object.hasOwn(out, k);
      },
      ownKeys() { for (const k of names) use(k); return names; },
      getOwnPropertyDescriptor(t, k) {
        if (typeof k !== "string" || !Object.hasOwn(out, k)) return undefined;
        return { value: this.get(t, k), enumerable: true, configurable: true, writable: false };
      },
      set: readOnly, defineProperty: readOnly, deleteProperty: readOnly,
    });
  }

  __d.provider = (at, config) => {
    const name = PROVIDER_NAMES[at];
    if (name === undefined) fail("E_UNKNOWN_PROVIDER", `no provider was loaded for the call at ${at}`);
    return provider(name, config);
  };

  globalThis.steier = Object.freeze({
    provider() { fail("E_PROGRAM", "call steier.provider directly, with its source written out, such as \"./providers/slicer\""); },
    stage: JSON.parse(__STAGE),
    secret: (name) => make({ kind: "secret", ref: `secret:${name}` }),
    asset,
    outputs,
    component: scoped,
  });

  const RealDate = Date;
  const nondet = () => fail("E_NONDETERMINISTIC", "a clock read");
  globalThis.Date = new Proxy(RealDate, {
    apply: nondet,
    construct(t, args, nt) { if (args.length === 0) nondet(); return Reflect.construct(t, args, nt); },
    get(t, k) { if (k === "now") return nondet; return Reflect.get(t, k); },
  });
  Math.random = () => fail("E_NONDETERMINISTIC", "a random number");

  const anyPending = (xs) => { for (const x of xs) { const i = lab(x); if (i && i.kind !== "known") return i; } };
  function guard(obj, name, why) {
    const orig = obj[name];
    Object.defineProperty(obj, name, { writable: true, configurable: true, value: { [name](...args) {
      const self = this;
      const i = anyPending(args) ?? (Array.isArray(self) || self instanceof Set || self instanceof Map ? anyPending([...(self instanceof Map ? self.keys() : self)]) : undefined);
      if (i) cutPlain(i, why);
      const s2 = Array.isArray(self) && self.some(lab) ? self.map(unwrapDeep) : self;
      return orig.apply(s2, args.map(unwrapDeep));
    } }[name] });
  }
  for (const m of ["includes", "indexOf", "lastIndexOf"]) guard(Array.prototype, m, `Array.${m} compares it by identity`);
  // includes of one pending value in a list of known ones is a question,
  // asked where the program decides on it.
  const guardedIncludes = Array.prototype.includes;
  Object.defineProperty(Array.prototype, "includes", { writable: true, configurable: true, value: { includes(...args) {
    const i = lab(args[0]);
    const list = Array.isArray(this) ? this.map(unwrapDeep) : undefined;
    if (i && (i.kind === "pending" || i.kind === "join") && args.length === 1 && list && !isSecretish(i) && list.every((x) => !lab(x) && isPrimitive(x))) {
      const operand = [...new Set(list)].sort((a, b) => (nativeStringify(a) < nativeStringify(b) ? -1 : 1));
      return asking(question(valueRef(i), "in", operand), false, refsOf(i), falsyOf(i));
    }
    return guardedIncludes.apply(this, args);
  } }.includes });
  // join of a list with a pending part is text that keeps it, as a
  // template does.
  const nativeJoin = Array.prototype.join;
  Object.defineProperty(Array.prototype, "join", { writable: true, configurable: true, value: { join(sep) {
    if (!Array.isArray(this) || !this.some(lab)) return nativeJoin.call(this, unwrapDeep(sep));
    const si = lab(sep);
    if (si && si.kind !== "known") cutPlain(si, "a join by it");
    const s = sep === undefined ? "," : String(unwrapDeep(sep));
    const list = [];
    this.forEach((x, n) => { if (n) list.push(s); if (x !== null && x !== undefined) list.push(lab(x) ? x : nativeJoin.call([x])); });
    return join(list);
  } }.join });
  // String(list) stays text, so a pending part in it is a plain cut there.
  Object.defineProperty(Array.prototype, "toString", { writable: true, configurable: true, value: { toString() { return nativeJoin.call(this); } }.toString });
  // A built-in that computes from a known value keeps where it came from,
  // so what takes the result still depends on its resource. On a pending
  // value it is a plain cut.
  function keepsFrom(obj, name, label) {
    const orig = obj[name];
    if (typeof orig !== "function") return;
    const wrapped = new Proxy(orig, {
      apply(t, self, args) {
        const p = anyPending(args);
        if (p) cutPlain(p, `${label} computes from it`);
        const from = [...new Set(args.flatMap((a) => lab(a)?.from ?? []))];
        return wrapKnown(Reflect.apply(t, self, args.map(unwrapDeep)), from);
      },
    });
    Object.defineProperty(obj, name, { writable: true, configurable: true, value: wrapped });
  }
  for (const m of Object.getOwnPropertyNames(Math)) if (m !== "random") keepsFrom(Math, m, `Math.${m}`);
  for (const m of ["parseInt", "parseFloat"]) keepsFrom(globalThis, m, m);
  for (const m of ["has", "add", "delete"]) guard(Set.prototype, m, `Set.${m} compares it by identity`);
  for (const m of ["get", "set", "has", "delete"]) guard(Map.prototype, m, `Map.${m} compares it by identity`);
  guard(Object, "is", "Object.is compares it by identity");

  globalThis.__d = __d;
  // __steierOutputs records the stack's outputs: the entry's named exports,
  // and the members of its default export, which is an object of them if
  // it is there. defaultAt is where the default export is.
  globalThis.__steierOutputs = (ns, defaultAt) => {
    const all = {};
    for (const k of Object.keys(ns)) if (k !== "default") all[k] = ns[k];
    if (Object.hasOwn(ns, "default")) {
      const at = defaultAt ? defaultAt.replace(/:\d+$/, "") : undefined;
      const fix = "outputs are named exports, such as export const url = ..., or the members of an object a default export gives";
      const d = ns.default, i = lab(d);
      const members = i
        ? (i.kind === "known" && isObj(i.value) && !Array.isArray(i.value) ? d : undefined)
        : (typeof d === "object" && d !== null && [Object.prototype, null].includes(Object.getPrototypeOf(d)) ? d : undefined);
      if (members === undefined) {
        const what = i ? (i.kind === "record" ? "a resource" : i.kind === "secret" ? "a secret handle" : i.kind === "known" ? givenAs[kindOf(i.value)] ?? "a value" : "a value known only after apply")
          : Array.isArray(d) ? "a list" : isObj(d) && typeof d !== "function" ? "an object that is not plain data" : givenAs[kindOf(d)] ?? "a value";
        fail("E_OUTPUTS", `the default export of steier.js is ${what}, not an object of outputs`, at, fix);
      }
      for (const k of Object.keys(members)) {
        if (Object.hasOwn(all, k)) fail("E_OUTPUTS", `${k} is both a named export of steier.js and a member of its default export`, at, fix);
        all[k] = members[k];
      }
    }
    const deps = new Set(), out = {};
    for (const k of Object.keys(all)) out[k] = ser(all[k], deps);
    __outputs(nativeStringify({ outputs: out, deps: [...deps].sort() }));
  };
})();
