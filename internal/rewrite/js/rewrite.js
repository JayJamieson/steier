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

// A provider's source is found before the program runs, so it must be
// written where steier.provider is called: a string literal, a conditional
// on steier.stage between sources, or a const at the top of the file bound
// to one of those.
const isProviderCall = (n) =>
  n.callee.type === "MemberExpression" && !n.callee.computed && n.callee.object.type === "Identifier" &&
  n.callee.object.name === "steier" && n.callee.property.type === "Identifier" && n.callee.property.name === "provider";

const unparen = (n) => { while (n && n.type === "ParenthesizedExpression") n = n.expression; return n; };

// Broken is a rule a file breaks at a place in it. rewrite returns it as
// the file's error, so Go gets its code and location as data.
class Broken extends Error {
  constructor(code, at, message) { super(message); this.code = code; this.at = at; }
}

const sourceError = (where, message) => new Broken("E_PROVIDER_SOURCE", where, message);

// bindings counts how many times the file binds each name, in any scope.
function bindings(ast) {
  const count = new Map();
  const add = (id) => count.set(id.name, (count.get(id.name) ?? 0) + 1);
  const pattern = (p) => {
    if (!p) return;
    switch (p.type) {
      case "Identifier": add(p); break;
      case "ObjectPattern": for (const q of p.properties) pattern(q.type === "RestElement" ? q.argument : q.value); break;
      case "ArrayPattern": for (const q of p.elements) pattern(q); break;
      case "AssignmentPattern": pattern(p.left); break;
      case "RestElement": pattern(p.argument); break;
    }
  };
  const visit = (n) => {
    switch (n.type) {
      case "VariableDeclarator": pattern(n.id); break;
      case "FunctionDeclaration": case "FunctionExpression": case "ArrowFunctionExpression":
        if (n.id) add(n.id);
        for (const q of n.params) pattern(q);
        break;
      case "ClassDeclaration": case "ClassExpression": if (n.id) add(n.id); break;
      case "CatchClause": pattern(n.param); break;
      case "ImportSpecifier": case "ImportDefaultSpecifier": case "ImportNamespaceSpecifier": add(n.local); break;
    }
    for (const c of children(n)) visit(c);
  };
  visit(ast);
  return count;
}

// patternNames returns the names a binding pattern binds, as an object's
// keys in the order written.
function patternNames(p, out = {}) {
  switch (p?.type) {
    case "Identifier": out[p.name] = true; break;
    case "ObjectPattern": for (const q of p.properties) patternNames(q.type === "RestElement" ? q.argument : q.value, out); break;
    case "ArrayPattern": for (const q of p.elements) patternNames(q, out); break;
    case "AssignmentPattern": patternNames(p.left, out); break;
    case "RestElement": patternNames(p.argument, out); break;
  }
  return out;
}

// topConsts maps each const declared at the top of the file to its value.
function topConsts(ast) {
  const out = new Map();
  for (let s of ast.body) {
    if (s.type === "ExportNamedDeclaration" && s.declaration) s = s.declaration;
    if (s.type !== "VariableDeclaration" || s.kind !== "const") continue;
    for (const d of s.declarations) if (d.id.type === "Identifier" && d.init) out.set(d.id.name, d.init);
  }
  return out;
}

const isStage = (n) => {
  n = unparen(n);
  return n.type === "MemberExpression" && !n.computed && n.object.type === "Identifier" && n.object.name === "steier" &&
    n.property.type === "Identifier" && n.property.name === "stage";
};
const isText = (n) => {
  n = unparen(n);
  return (n.type === "Literal" && typeof n.value === "string") || (n.type === "TemplateLiteral" && n.expressions.length === 0);
};
const text = (n) => { n = unparen(n); return n.type === "Literal" ? n.value : n.quasis[0].value.cooked; };

// stageTest reads a condition on steier.stage alone, so the loader can
// answer it for each stage without running the program.
function stageTest(n, where) {
  n = unparen(n);
  if (n.type === "BinaryExpression" && ["===", "==", "!==", "!="].includes(n.operator)) {
    let lit = null;
    if (isStage(n.left) && isText(n.right)) lit = n.right;
    if (isStage(n.right) && isText(n.left)) lit = n.left;
    if (lit) {
      const is = { op: "is", stage: text(lit) };
      return n.operator.startsWith("!") ? { op: "not", args: [is] } : is;
    }
  }
  if (n.type === "UnaryExpression" && n.operator === "!") return { op: "not", args: [stageTest(n.argument, where)] };
  if (n.type === "LogicalExpression" && (n.operator === "&&" || n.operator === "||")) {
    return { op: n.operator === "&&" ? "and" : "or", args: [stageTest(n.left, where), stageTest(n.right, where)] };
  }
  throw sourceError(where, `a conditional provider source may test only steier.stage against a string, such as steier.stage === "prod"`);
}

// sourceExpr reads a provider source: a literal, a conditional on the stage
// between sources, or a const at the top of the file bound to one of those.
// seen holds the consts being read, so one bound to itself is refused.
function sourceExpr(n, where, consts, bound, seen = new Set()) {
  n = unparen(n);
  if (n && isText(n)) return { value: text(n) };
  if (n && n.type === "ConditionalExpression") {
    return { if: stageTest(n.test, where), then: sourceExpr(n.consequent, where, consts, bound, seen), else: sourceExpr(n.alternate, where, consts, bound, seen) };
  }
  if (n && n.type === "Identifier") {
    const init = consts.get(n.name);
    if (init === undefined) throw sourceError(where, `${n.name} is not a const at the top of this file, so steier cannot read the provider source it holds. Write the source in the call, or bind it with a top-level const`);
    if (bound.get(n.name) !== 1) throw sourceError(where, `${n.name} is bound more than once in this file, so steier cannot tell which provider source it holds`);
    if (seen.has(n.name)) throw sourceError(where, `the const ${n.name} is bound to itself`);
    return sourceExpr(init, where, consts, bound, new Set([...seen, n.name]));
  }
  throw sourceError(where, `steier.provider takes a source written out where it is called: a string such as "./providers/slicer", a conditional on steier.stage between strings, or a const at the top of the file bound to one of those`);
}

const lineBreaks = (s) => (s.match(/\r\n|[\n\r\u2028\u2029]/g) ?? []).length;

// rewrite instruments one file, or returns { error: { code, at, message } }
// for a rule it breaks: a syntax error, or a provider source steier cannot
// read.
export function rewrite(src, file) {
  try {
    return rewriteFile(src, file);
  } catch (e) {
    if (e instanceof Broken) return { error: { code: e.code, at: e.at, message: e.message } };
    throw e;
  }
}

function rewriteFile(src, file) {
  let ast;
  try {
    ast = parse(src, { ecmaVersion: "latest", sourceType: "module", preserveParens: true, locations: true });
  } catch (e) {
    if (!(e instanceof SyntaxError) || !e.loc) throw e;
    // acorn ends its message with (line:column), which at now holds.
    throw new Broken("E_SYNTAX", `${file}:${e.loc.line}:${e.loc.column + 1}`, e.message.replace(/ \(\d+:\d+\)$/, ""));
  }
  const opens = new Map(), closes = new Map(), over = new Map();
  const open = (o, t) => { if (!opens.has(o)) opens.set(o, []); opens.get(o).push(t); };
  const close = (o, t) => { if (!closes.has(o)) closes.set(o, []); closes.get(o).unshift(t); };
  const overwrite = (s, e, t) => { if (over.has(s)) throw new Error("overlapping overwrite at " + s); over.set(s, { e, t }); };
  const site = (n) => JSON.stringify(`${file}:${n.loc.start.line}:${n.loc.start.column + 1}`);
  const wrap = (n, fn, extra = "") => { open(n.start, `__d.${fn}(`); close(n.end, `, ${site(n)}${extra})`); };

  let edits = 0;
  const providers = [];
  // What the file imports and exports, so steier can confine a provider's
  // components to its folder and name them without running them.
  const imports = [], exports = [], exportAll = [];
  // defaultAt is where the file's default export is, if it has one.
  let defaultAt;
  const at = (n) => `${file}:${n.loc.start.line}:${n.loc.start.column + 1}`;
  const exportName = (n) => (n.type === "Literal" ? n.value : n.name);
  let consts = null, bound = null;
  function visit(n) {
    switch (n.type) {
      case "ImportDeclaration":
        imports.push({ spec: n.source.value, at: at(n) }); break;
      case "ImportExpression": {
        const s = unparen(n.source);
        imports.push({ spec: isText(s) ? text(s) : "", dynamic: true, at: at(n) }); break;
      }
      case "ExportAllDeclaration":
        imports.push({ spec: n.source.value, at: at(n) });
        if (n.exported) exports.push(exportName(n.exported));
        else exportAll.push(n.source.value);
        if (n.exported && exportName(n.exported) === "default") defaultAt ??= at(n);
        break;
      case "ExportNamedDeclaration":
        if (n.source) imports.push({ spec: n.source.value, at: at(n) });
        for (const s of n.specifiers) {
          exports.push(exportName(s.exported));
          if (exportName(s.exported) === "default") defaultAt ??= at(s);
        }
        if (n.declaration?.id) exports.push(n.declaration.id.name);
        for (const d of n.declaration?.declarations ?? []) exports.push(...Object.keys(patternNames(d.id)));
        break;
      case "ExportDefaultDeclaration":
        exports.push("default"); defaultAt ??= at(n); break;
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
      case "ObjectExpression":
        // { ...x }, a copy of one value, asks the prelude: the copy of a
        // list known only after apply is an object known only after apply.
        if (n.properties.length === 1 && n.properties[0].type === "SpreadElement") {
          const arg = n.properties[0].argument;
          overwrite(n.start, arg.start, "__d.copy(");
          overwrite(arg.end, n.end, ")"); edits++;
        }
        break;
      case "TaggedTemplateExpression":
        for (const e of n.quasi.expressions) visit(e);
        visit(n.tag); return;
      case "CallExpression":
        if (isProviderCall(n)) {
          const a = n.arguments[0];
          const where = `${file}:${n.loc.start.line}:${n.loc.start.column + 1}`;
          if (n.arguments.length > 2) throw sourceError(where, "steier.provider takes a source and a config");
          if (a && a.type === "SpreadElement") throw sourceError(where, "steier.provider takes its source as a plain argument, not a spread");
          if (!consts) { consts = topConsts(ast); bound = bindings(ast); }
          const source = sourceExpr(a, where, consts, bound);
          // The loader answers the source for the stage, and the call finds
          // its provider by where it is.
          overwrite(n.callee.start, a.end, `__d.provider(${JSON.stringify(where)}`);
          providers.push({ at: where, source });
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
    // An overwrite keeps the line breaks of what it replaces, after its
    // text, so every line of the file keeps its number: a stack names the
    // line the author wrote.
    if (w) { out += w.t + "\n".repeat(lineBreaks(src.slice(o, w.e))); i = w.e; }
  }
  out += src.slice(i);
  return { code: out, edits, providers, imports, exports, exportAll, defaultAt };
}
