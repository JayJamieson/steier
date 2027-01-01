// SPDX-License-Identifier: MIT

import { parse } from "./acorn.mjs";

function isNode(x) { return x && typeof x.type === "string" && typeof x.start === "number"; }

function children(node) {
  const out = [];
  for (const k of Object.keys(node)) {
    if (k === "loc") continue;
    const v = node[k];
    if (Array.isArray(v)) { for (const c of v) if (isNode(c)) out.push(c); }
    else if (isNode(v)) out.push(v);
  }
  return out;
}

const WRAPPED_BINARY = new Set(["+", "-", "*", "/", "%", "**", "===", "!==", "==", "!=", "<", ">", "<=", ">="]);
const LOGICAL = { "&&": "and", "||": "or", "??": "nullish" };

// A provider's folder is found before the program runs, so the path must be
// written out where steier.provider is called.
const isProviderCall = (n) =>
  n.callee.type === "MemberExpression" && !n.callee.computed && n.callee.object.type === "Identifier" &&
  n.callee.object.name === "steier" && n.callee.property.type === "Identifier" && n.callee.property.name === "provider";

export function rewrite(src, file) {
  const ast = parse(src, { ecmaVersion: "latest", sourceType: "module", preserveParens: true, locations: true });
  const opens = new Map(), closes = new Map(), over = new Map();
  const open = (o, t) => { if (!opens.has(o)) opens.set(o, []); opens.get(o).push(t); };
  const close = (o, t) => { if (!closes.has(o)) closes.set(o, []); closes.get(o).unshift(t); };
  const overwrite = (s, e, t) => { if (over.has(s)) throw new Error("overlapping overwrite at " + s); over.set(s, { e, t }); };
  const site = (n) => JSON.stringify(`${file}:${n.loc.start.line}:${n.loc.start.column + 1}`);
  const wrap = (n, fn, extra = "") => { open(n.start, `__d.${fn}(`); close(n.end, `, ${site(n)}${extra})`); };

  let edits = 0;
  const providers = [];
  function visit(n) {
    switch (n.type) {
      case "IfStatement": case "WhileStatement": case "DoWhileStatement": case "ConditionalExpression":
        wrap(n.test, "test"); edits++; break;
      case "ForStatement":
        if (n.test) { wrap(n.test, "test"); edits++; } break;
      case "SwitchStatement":
        wrap(n.discriminant, "plain"); edits++; break;
      case "BinaryExpression":
        if (WRAPPED_BINARY.has(n.operator)) {
          open(n.start, `__d.op(${JSON.stringify(n.operator)}, `);
          overwrite(n.left.end, n.right.start, ", ");
          close(n.end, `, ${site(n)})`); edits++;
        }
        break;
      case "LogicalExpression":
        open(n.start, `__d.${LOGICAL[n.operator]}(`);
        overwrite(n.left.end, n.right.start, ", () => (");
        close(n.end, `), ${site(n)})`); edits++; break;
      case "UnaryExpression":
        if (n.operator === "typeof" && n.argument.type === "Identifier") {
          const x = n.argument.name;
          overwrite(n.start, n.end, `(typeof ${x} === "undefined" ? "undefined" : __d.typeof(${x}, ${site(n)}))`);
          edits++; return;
        }
        if (n.operator === "!" || n.operator === "typeof" || n.operator === "-" || n.operator === "+") {
          overwrite(n.start, n.argument.start, `__d.unary(${JSON.stringify(n.operator)}, `);
          close(n.end, `, ${site(n)})`); edits++;
        }
        break;
      case "AssignmentExpression":
        if (n.operator !== "=" && n.left.type === "Identifier" && WRAPPED_BINARY.has(n.operator.slice(0, -1))) {
          const x = n.left.name;
          overwrite(n.start, n.right.start, `${x} = __d.op(${JSON.stringify(n.operator.slice(0, -1))}, ${x}, `);
          close(n.end, `, ${site(n)})`); edits++;
        }
        break;
      case "TemplateLiteral":
        if (n.expressions.length > 0) {
          const cooked = JSON.stringify(n.quasis.map((q) => q.value.cooked));
          const ex = n.expressions;
          overwrite(n.start, ex[0].start, `__d.tpl(${cooked}, [`);
          for (let i = 0; i + 1 < ex.length; i++) overwrite(ex[i].end, ex[i + 1].start, ", ");
          overwrite(ex[ex.length - 1].end, n.end, `], ${site(n)})`); edits++;
        }
        break;
      case "TaggedTemplateExpression":
        for (const e of n.quasi.expressions) visit(e);
        visit(n.tag); return;
      case "CallExpression":
        if (isProviderCall(n)) {
          const a = n.arguments[0];
          const where = `${file}:${n.loc.start.line}:${n.loc.start.column + 1}`;
          if (!a || a.type !== "Literal" || typeof a.value !== "string") {
            throw new Error(`${where}: steier.provider takes a string literal path, such as "./providers/slicer"`);
          }
          if (!a.value.startsWith("./") && !a.value.startsWith("../")) {
            throw new Error(`${where}: the provider path ${JSON.stringify(a.value)} must start with ./ or ../`);
          }
          if (n.arguments.length > 2) throw new Error(`${where}: steier.provider takes a path and a config`);
          overwrite(n.callee.start, n.callee.end, "__d.provider");
          open(a.start, `${JSON.stringify(file)}, `);
          providers.push({ path: a.value, at: where });
          edits++;
          for (const c of n.arguments.slice(1)) visit(c);
          return;
        }
        if (n.callee.type === "MemberExpression" && !n.callee.computed && n.callee.object.type === "Identifier" &&
            n.callee.object.name === "JSON" && n.callee.property.name === "stringify") {
          overwrite(n.callee.start, n.callee.end, "__d.stringify"); edits++;
          for (const a of n.arguments) visit(a);
          return;
        }
        break;
    }
    for (const c of children(n)) visit(c);
  }
  visit(ast);

  let out = "", i = 0;
  const offsets = new Set([...opens.keys(), ...closes.keys(), ...over.keys()]);
  const sorted = [...offsets].sort((a, b) => a - b);
  for (const o of sorted) {
    if (o < i) continue;
    out += src.slice(i, o);
    i = o;
    for (const t of closes.get(o) ?? []) out += t;
    for (const t of opens.get(o) ?? []) out += t;
    const w = over.get(o);
    if (w) { out += w.t; i = w.e; }
  }
  out += src.slice(i);
  return { code: out, edits, providers };
}
