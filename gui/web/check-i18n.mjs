#!/usr/bin/env node
/* Copyright (C) 2026 RuSheng920 — tdl-gui (AGPL-3.0-or-later), fork of github.com/iyear/tdl */
/* SPDX-License-Identifier: AGPL-3.0-or-later */
/* check-i18n.mjs — verify gui/web/i18n.json against gui/web/app.js + index.html.
 *
 * No dependencies. Usage:
 *   node gui/web/check-i18n.mjs            # assert, exit 1 on any problem
 *   node gui/web/check-i18n.mjs --unused   # also list keys nothing references
 *
 * What it checks
 *   1. every literal `t('a.b')` key exists in zh-CN and in en
 *   2. every dynamic family `t('prefix.' + expr)` resolves to keys that exist
 *      in both languages (members come from quoted fallbacks in the expression
 *      plus the declared value sets below)
 *   3. every `data-i18n` / `data-i18n-title` / `data-i18n-ph` attribute in
 *      index.html exists in both languages
 *   4. zh-CN and en have identical key sets and identical {placeholder} sets
 *
 * A dynamic member the script cannot resolve is an ERROR, not a pass: an
 * unverifiable key is exactly how a raw key ends up on screen.
 */
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const APP = join(here, 'app.js');
const HTML = join(here, 'index.html');
const I18N = join(here, 'i18n.json');

/* ------------------------------------------------------------------ */
/* value sets: which strings a dynamic suffix can be                    */
/* ------------------------------------------------------------------ */
const VIEWS = ['download', 'chats', 'upload', 'settings', 'doctor'];      /* VIEWS in app.js */
const CONN = ['online', 'connecting', 'reconnecting', 'offline'];         /* setConn() callers */
const TASK_KINDS = ['download', 'upload', 'export'];                      /* task.kind */
const TASK_STATUS = ['queued', 'running', 'done', 'error', 'canceled'];   /* statusClass() */
const CHAT_TYPES = ['private', 'group', 'channel', 'unknown'];            /* chatTypeClass() */
const FILES_FILTERS = ['all', 'photo', 'video', 'audio', 'document'];     /* FILES_FILTERS */
const MSG_KINDS = ['text', 'photo', 'video', 'audio', 'document', 'other']; /* msgKind() */
const LANGS = ['zh-CN', 'en'];
const THEMES = ['dark', 'light'];
const LOGIN_STAGES = ['connecting', 'qr', 'waiting', 'need_2fa', 'code_sent', 'done', 'error'];

/* family prefix -> identifier -> possible values */
const VALUE_SETS = {
  'page.': { v: VIEWS, view: VIEWS, 'Store.view': VIEWS },
  'topbar.conn.': { 'Store.conn': CONN, conn: CONN },
  'task.kind.': { 'task.kind': TASK_KINDS, kind: TASK_KINDS },
  'task.status.': { st: TASK_STATUS, status: TASK_STATUS },
  'chats.type.': {
    type: CHAT_TYPES, 'chat.type': CHAT_TYPES, 'sel.type': CHAT_TYPES,
    'c.type': CHAT_TYPES, 'u.chat.type': CHAT_TYPES,
  },
  'files.filter.': { k: FILES_FILTERS, filter: FILES_FILTERS, 'F.filter': FILES_FILTERS },
  'files.kind.': { k: MSG_KINDS, kind: MSG_KINDS },
  'lang.label.': { l: LANGS, lang: LANGS },
  'settings.theme.': { th: THEMES, theme: THEMES },
  'login.sub.': { 'Store.login.stage': LOGIN_STAGES, stage: LOGIN_STAGES },
};

/* ------------------------------------------------------------------ */
/* Strip comments and produce two index-aligned views of the source:    */
/*   code — string/regex bodies replaced by spaces, so a `t(` that       */
/*          happens to sit inside a string literal is not treated as a   */
/*          call and paren matching never trips on string contents       */
/*   full — comments removed, string bodies intact, used to read the     */
/*          argument text once the boundaries are known                  */
/* Newlines are preserved in both, so reported line numbers are accurate.*/
/* ------------------------------------------------------------------ */
const REGEX_PRECEDERS = new Set('([{,;:=!&|?+-*%<>~^'.split(''));
const KEYWORDS = ['return', 'typeof', 'case', 'in', 'of', 'new', 'delete', 'void',
  'instanceof', 'do', 'else', 'yield', 'await'];

function scan(src) {
  let code = '';
  let full = '';
  let i = 0;
  const n = src.length;
  let lastSig = '';
  let lastWord = '';
  const pushCode = (ch, keep) => { code += keep ? ch : (ch === '\n' ? '\n' : ' '); };
  const pushFull = (ch) => { full += ch; };
  const push = (ch, keep) => { pushCode(ch, keep); pushFull(ch); };
  while (i < n) {
    const c = src[i];
    const d = src[i + 1];
    if (c === '/' && d === '/') {
      while (i < n && src[i] !== '\n') { pushCode(src[i], false); pushFull(' '); i++; }
      continue;
    }
    if (c === '/' && d === '*') {
      pushCode(' ', false); pushFull(' ');
      pushCode(' ', false); pushFull(' ');
      i += 2;
      while (i < n && !(src[i] === '*' && src[i + 1] === '/')) {
        pushCode(src[i], false);
        pushFull(src[i] === '\n' ? '\n' : ' ');
        i++;
      }
      if (i < n) { pushCode(' ', false); pushFull(' '); pushCode(' ', false); pushFull(' '); i += 2; }
      continue;
    }
    if (c === '"' || c === "'" || c === '`') {
      const q = c;
      push(q, true);
      i++;
      while (i < n) {
        if (src[i] === '\\') {
          pushCode(src[i], false); pushFull(src[i]);
          if (i + 1 < n) { pushCode(src[i + 1], false); pushFull(src[i + 1]); }
          i += 2;
          continue;
        }
        if (src[i] === q) break;
        pushCode(src[i], false);
        pushFull(src[i]);
        i++;
      }
      if (i < n) { push(q, true); i++; }
      lastSig = q;
      lastWord = '';
      continue;
    }
    if (c === '/') {
      const isRegex = lastSig === '' || REGEX_PRECEDERS.has(lastSig) || KEYWORDS.indexOf(lastWord) >= 0;
      if (isRegex) {
        push(c, true);
        i++;
        let inClass = false;
        while (i < n) {
          const ch = src[i];
          if (ch === '\\') {
            pushCode(ch, false); pushFull(ch);
            if (i + 1 < n) { pushCode(src[i + 1], false); pushFull(src[i + 1]); }
            i += 2;
            continue;
          }
          if (ch === '\n') break;
          if (ch === '/' && !inClass) break;
          if (ch === '[') inClass = true;
          else if (ch === ']') inClass = false;
          pushCode(ch, false);
          pushFull(ch);
          i++;
        }
        if (i < n && src[i] === '/') { push('/', true); i++; }
        lastSig = '/';
        lastWord = '';
        continue;
      }
    }
    push(c, true);
    if (!/\s/.test(c)) {
      lastSig = c;
      lastWord = /[A-Za-z_$]/.test(c) ? lastWord + c : '';
    }
    i++;
  }
  return { code, full };
}

/* ------------------------------------------------------------------ */
/* argument-list helpers                                                */
/* ------------------------------------------------------------------ */
function splitTopLevel(text, sep) {
  const parts = [];
  let depth = 0;
  let cur = '';
  let quote = '';
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (quote) {
      cur += c;
      if (c === '\\') { cur += text[i + 1] || ''; i++; continue; }
      if (c === quote) quote = '';
      continue;
    }
    if (c === '"' || c === "'" || c === '`') { quote = c; cur += c; continue; }
    if (c === '(' || c === '[' || c === '{') depth++;
    else if (c === ')' || c === ']' || c === '}') depth--;
    if (c === sep && depth === 0) { parts.push(cur); cur = ''; continue; }
    cur += c;
  }
  parts.push(cur);
  return parts;
}

/* read the balanced argument list that starts just after the opening `(` */
function readArgs(src, afterOpen) {
  let depth = 1;
  let quote = '';
  for (let i = afterOpen; i < src.length; i++) {
    const c = src[i];
    if (quote) {
      if (c === '\\') { i++; continue; }
      if (c === quote) quote = '';
      continue;
    }
    if (c === '"' || c === "'" || c === '`') { quote = c; continue; }
    if (c === '(' || c === '[' || c === '{') depth++;
    else if (c === ')' || c === ']' || c === '}') {
      depth--;
      if (depth === 0) return { text: src.slice(afterOpen, i), end: i };
    }
  }
  return null;
}

const KEY_RE = /^[A-Za-z0-9_]+(?:\.[A-Za-z0-9_\-]+)*$/;
const STR_RE = /^'((?:[^'\\]|\\.)*)'$/;

function stringLiterals(text) {
  const out = [];
  for (const m of text.matchAll(/'((?:[^'\\]|\\.)*)'/g)) out.push(m[1]);
  return out;
}

/* literals that are operands of === / !== / == / != are not key members */
function comparisonLiterals(text) {
  const out = new Set();
  for (const m of text.matchAll(/(?:===|!==|==|!=)\s*'((?:[^'\\]|\\.)*)'/g)) out.add(m[1]);
  return out;
}

/* resolve one `+`-separated segment to the set of strings it can produce */
function segmentValues(seg, prefix) {
  const trimmed = seg.trim();
  const single = STR_RE.exec(trimmed);
  if (single) return { values: [single[1]] };

  const values = new Set();
  const compared = comparisonLiterals(trimmed);
  for (const lit of stringLiterals(trimmed)) {
    if (!compared.has(lit)) values.add(lit);
  }

  /* identifiers are scanned from a copy with every string literal blanked out,
     otherwise `|| 'download'` contributes a bogus `download` identifier */
  const bare = trimmed.replace(/'(?:[^'\\]|\\.)*'/g, "''");
  const ids = [...bare.matchAll(/[A-Za-z_$][A-Za-z0-9_$]*(?:\.[A-Za-z_$][A-Za-z0-9_$]*)*/g)].map((m) => m[0]);
  /* drop object roots that only appear as a prefix of a longer member (`chat` in `chat.type`) */
  const meaningful = ids.filter((id) => !ids.some((o) => o !== id && o.startsWith(id + '.')));
  const sets = VALUE_SETS[prefix] || {};
  for (const id of meaningful) {
    if (sets[id]) { sets[id].forEach((v) => values.add(v)); continue; }
    if (/^(?:String|Number|Boolean|Math|Date|JSON|Object|Array|parseInt|parseFloat|isNaN|true|false|null|undefined)$/.test(id)) continue;
    /* An unknown identifier next to string literals is a condition/discriminant
       (`mode === 'files' ? 'a' : 'b'`), which cannot change the key set.
       An unknown identifier with no literals at all is an unverifiable member. */
    if (values.size) continue;
    return { unresolved: id };
  }
  return { values: [...values] };
}

function product(lists) {
  let acc = [''];
  for (const list of lists) {
    const next = [];
    for (const a of acc) for (const b of list) next.push(a + b);
    acc = next;
  }
  return acc;
}

function lineOf(src, index) {
  let line = 1;
  for (let i = 0; i < index && i < src.length; i++) if (src[i] === '\n') line++;
  return line;
}

/* ------------------------------------------------------------------ */
const problems = [];
const referenced = new Set();
const dynamicNotes = [];

const raw = readFileSync(APP, 'utf8');
const { code, full } = scan(raw);
if (code.length !== full.length) {
  console.error('internal error: scan() views are not index-aligned');
  process.exit(2);
}
const i18n = JSON.parse(readFileSync(I18N, 'utf8'));
const langs = Object.keys(i18n);
const zh = i18n['zh-CN'] || {};
const en = i18n['en'] || {};

/* 1 + 2: every t(...) call in app.js */
for (const m of code.matchAll(/\bt\(/g)) {
  const at = m.index;
  const before = code.slice(Math.max(0, at - 12), at);
  if (/function\s+$/.test(before)) continue;            /* the declaration */
  const args = readArgs(code, at + m[0].length);
  if (!args) continue;
  const first = splitTopLevel(full.slice(at + m[0].length, args.end), ',')[0].trim();
  if (!first) continue;
  const line = lineOf(full, at);
  const shown = first.replace(/\s+/g, ' ').slice(0, 90);

  /* first arg is a bare identifier chain: the three data-* attribute lookups */
  if (/^[A-Za-z_$][A-Za-z0-9_$.[\]]*$/.test(first)) {
    if (!/^el\.dataset\.i18n/.test(first)) {
      problems.push(`app.js:${line}: cannot verify key from variable \`${shown}\``);
    }
    continue;
  }

  /* pure literal */
  const lit = STR_RE.exec(first);
  if (lit) {
    if (!KEY_RE.test(lit[1])) problems.push(`app.js:${line}: \`t(${shown})\` is not a dotted key`);
    else referenced.add(lit[1]);
    continue;
  }

  /* concatenation / ternary / fallback expression */
  const segments = splitTopLevel(first, '+').map((s) => s.trim()).filter(Boolean);
  const lists = [];
  let prefix = '';
  let bad = null;
  const head = segments.length > 1 ? STR_RE.exec(segments[0]) : null;
  if (segments.length > 1 && !head) {
    problems.push(`app.js:${line}: cannot resolve \`${shown}\` (first segment is not a literal prefix)`);
    continue;
  }
  if (head) prefix = head[1];
  segments.forEach((seg, idx) => {
    if (bad) return;
    const res = segmentValues(seg, prefix);
    if (res.unresolved) { bad = res.unresolved; return; }
    if (!res.values.length) { bad = '(no candidates)'; return; }
    lists.push(res.values);
  });
  if (bad) {
    problems.push(`app.js:${line}: cannot resolve members of \`${shown}\` (unknown \`${bad}\`); ` +
      `add \`${bad}\` to VALUE_SETS in check-i18n.mjs`);
    continue;
  }
  const keys = product(lists);
  dynamicNotes.push(`app.js:${line}: ${shown} -> ${keys.length} key(s)`);
  for (const k of keys) if (KEY_RE.test(k)) referenced.add(k);
}

/* 3: data-i18n* attributes in index.html */
const html = readFileSync(HTML, 'utf8');
for (const m of html.matchAll(/data-i18n(?:-title|-ph)?="([^"]+)"/g)) referenced.add(m[1]);

/* 4: assertions */
for (const key of [...referenced].sort()) {
  const miss = [];
  if (!Object.prototype.hasOwnProperty.call(zh, key)) miss.push('zh-CN');
  if (!Object.prototype.hasOwnProperty.call(en, key)) miss.push('en');
  if (miss.length) problems.push(`missing key \`${key}\` in ${miss.join(' and ')}`);
}

const zhKeys = new Set(Object.keys(zh));
const enKeys = new Set(Object.keys(en));
for (const k of [...zhKeys].sort()) {
  if (!enKeys.has(k)) problems.push(`key \`${k}\` exists in zh-CN but not in en`);
}
for (const k of [...enKeys].sort()) {
  if (!zhKeys.has(k)) problems.push(`key \`${k}\` exists in en but not in zh-CN`);
}

/* placeholder symmetry: {name} sets must match across languages */
const placeholders = (s) => [...String(s).matchAll(/\{(\w+)\}/g)].map((x) => x[1]).sort().join(',');
for (const k of [...zhKeys].sort()) {
  if (!enKeys.has(k)) continue;
  if (placeholders(zh[k]) !== placeholders(en[k])) {
    problems.push(`key \`${k}\` has different placeholders: zh-CN {${placeholders(zh[k])}} vs en {${placeholders(en[k])}}`);
  }
}

/* ------------------------------------------------------------------ */
if (process.argv.includes('--unused')) {
  const unused = [...zhKeys].filter((k) => !referenced.has(k)).sort();
  console.log(`unreferenced keys (${unused.length}):`);
  for (const k of unused) console.log('  ' + k);
  console.log('');
}

console.log(`languages: ${langs.join(', ')}`);
console.log(`keys: zh-CN=${zhKeys.size} en=${enKeys.size}`);
console.log(`referenced: ${referenced.size} (literal + dynamic + data-i18n)`);
for (const note of dynamicNotes) console.log('  dynamic ' + note);

if (problems.length) {
  console.error(`\n${problems.length} problem(s):`);
  for (const p of problems) console.error('  - ' + p);
  process.exit(1);
}
console.log('\nOK: every referenced key exists in zh-CN and en; key sets are symmetric.');
