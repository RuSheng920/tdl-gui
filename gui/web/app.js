'use strict';
/* Copyright (C) 2026 RuSheng920 — tdl-gui (AGPL-3.0-or-later), fork of github.com/iyear/tdl */
/* SPDX-License-Identifier: AGPL-3.0-or-later */
/* tdl GUI front end — vanilla JS, hash routing, SSE driven.
   Contract: tdl/gui/API.md. No external requests, no build step. */

/* AGPL-3.0 要求界面上能拿到源码和协议出处，这两个地址就是给用户点的。 */
const SOURCE_URL = 'https://github.com/RuSheng920/tdl-gui';
const UPSTREAM_URL = 'https://github.com/iyear/tdl';

/* ------------------------------------------------------------------ */
/* tiny helpers                                                       */
/* ------------------------------------------------------------------ */
const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => Array.prototype.slice.call(root.querySelectorAll(sel));

function esc(v) {
  return String(v == null ? '' : v).replace(/[&<>"']/g, (c) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  })[c]);
}

function setPath(obj, path, value) {
  const parts = path.split('.');
  let cur = obj;
  for (let i = 0; i < parts.length - 1; i++) cur = cur[parts[i]];
  cur[parts[parts.length - 1]] = value;
}

function num(v, dflt) {
  const n = parseInt(v, 10);
  return Number.isFinite(n) ? n : dflt;
}

function clampInt(v, dflt, min, max) {
  const n = parseInt(v, 10);
  if (!Number.isFinite(n)) return dflt;
  return Math.min(max, Math.max(min, n));
}

function fmtBytes(n) {
  if (!n || n < 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let v = n, i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  const digits = i === 0 ? 0 : v >= 100 ? 0 : v >= 10 ? 1 : 2;
  return v.toFixed(digits) + ' ' + units[i];
}

function fmtSpeed(n) { return fmtBytes(n) + '/s'; }

function fmtDur(sec) {
  const s = Math.max(0, Math.round(sec || 0));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const ss = s % 60;
  const pad = (x) => String(x).padStart(2, '0');
  return h > 0 ? h + ':' + pad(m) + ':' + pad(ss) : m + ':' + pad(ss);
}

function locale() { return Store.lang === 'en' ? 'en-US' : 'zh-CN'; }

function fmtClock(iso) {
  if (!iso) return '';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;
  try {
    return new Intl.DateTimeFormat(locale(), { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false }).format(d);
  } catch (e) { return d.toTimeString().slice(0, 8); }
}

function fmtDateTime(iso) {
  if (!iso) return '';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;
  /* 跨年的任务必须带年份，否则去年的和今年的在列表里长得一模一样 */
  const opts = { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false };
  if (d.getFullYear() !== new Date().getFullYear()) opts.year = 'numeric';
  try {
    return new Intl.DateTimeFormat(locale(), opts).format(d);
  } catch (e) { return iso; }
}

/* pct：进度条宽度。itemsDone >= itemsTotal 就是 100%，哪怕字节数没到——
   部分文件失败时后端给的 doneBytes 会小于 totalBytes，不这样处理就会出现
   「徽标写已完成、进度条卡在 99.6%」的自相矛盾。字节差额交给 pctTitle 说明。 */
function pct(task) {
  if (!task) return 0;
  const it = task.itemsTotal || 0;
  const itDone = task.itemsDone || 0;
  if (it > 0 && itDone >= it) return 100;
  if (task.status === 'done') return 100;
  const total = task.totalBytes || 0;
  if (total > 0) return Math.min(99.6, (task.doneBytes || 0) / total * 100);
  if (it > 0) return Math.min(99.6, itDone / it * 100);
  return 0;
}

/* pctTitle：进度条已经 100% 但字节没到时的说明，放进 title 提示里 */
function pctTitle(task) {
  if (!task) return '';
  const total = task.totalBytes || 0;
  const done = task.doneBytes || 0;
  if (!total || done >= total) return '';
  if (pct(task) < 100) return '';
  return t('task.bytesShort', { done: fmtBytes(done), total: fmtBytes(total) });
}

function initialOf(name) {
  const s = String(name || '?').trim();
  if (!s) return '?';
  /* Array.from 按码点切；slice(0,1) 会把 emoji 劈成半个代理对，显示成豆腐块 */
  const chars = Array.from(s);
  return chars.length ? chars[0].toUpperCase() : '?';
}

/* ------------------------------------------------------------------ */
/* state                                                              */
/* ------------------------------------------------------------------ */
const Store = {
  lang: 'zh-CN',
  theme: 'dark',
  view: 'download',
  state: null,
  config: null,
  tasks: [],
  expanded: new Set(),
  chats: { list: [], loading: false, loaded: false, error: '', updatedAt: '', cached: false, query: '', selected: null },
  logs: [],
  checks: [],
  doctorRunning: false,
  logAutoscroll: true,
  conn: 'connecting',
  form: {
    urls: '', dir: '', files: [], include: '', exclude: '', threads: 4, limit: 2,
    skipSame: false, rewriteExt: false, group: false, desc: false, takeout: false,
    advOpen: false,
  },
  settings: {
    downloadDir: '', proxy: '', threads: 4, limit: 2, poolSize: 8, namespace: 'default',
    template: '', language: 'zh-CN', theme: 'dark',
  },
  /* settingsDirty：设置页有没保存的输入。脏的时候 SSE 推来的 config 不能覆盖
     Store.settings，applyState 也不能整页重绘，否则没保存的输入会被悄悄冲掉。 */
  settingsDirty: false,
  saveArmed: 0,
  leaveArmed: 0,
  logoutArmed: 0,
  quitArmed: 0,
  removeArmed: { id: '', at: 0 },
  /* removed：用户点过「移除」的任务 id，迟到的 SSE task 事件不能把它们复活 */
  removed: new Set(),
  /* collapsed：用户手动收起过明细的任务 id（≤20 个文件默认展开） */
  collapsed: new Set(),
  lastDownload: { byId: {}, last: null },
  upload: { chat: null, paths: [], caption: '', photo: false, remove: false },
  fs: { open: false, mode: 'dir', path: '', parent: '', dirs: [], files: [], drives: [], selected: [], loading: false, error: '' },
  login: { open: false, stage: '', qrPng: '', qrUrl: '', error: '', phoneMode: false },
  accountMenu: false,
  files: {
    open: false, chat: null, items: [], ids: {}, selected: new Set(), next: 0, hasMore: true,
    loading: false, error: '', filter: 'all', busy: false, pages: 0,
    counts: { all: 0, photo: 0, video: 0, audio: 0, document: 0 }, topDayKey: '',
  },
};

let I18N = {};

function t(key, vars) {
  const table = I18N[Store.lang] || I18N['en'] || {};
  let s = table[key];
  if (s == null) s = (I18N['en'] || {})[key];
  if (s == null) s = key;
  if (vars) s = s.replace(/\{(\w+)\}/g, (m, k) => (vars[k] != null ? String(vars[k]) : m));
  return s;
}

/* ------------------------------------------------------------------ */
/* api                                                               */
/* ------------------------------------------------------------------ */
async function api(path, opts) {
  const o = opts || {};
  const init = { method: o.method || 'GET', credentials: 'same-origin', headers: {} };
  if (o.body !== undefined) {
    init.headers['Content-Type'] = 'application/json; charset=utf-8';
    init.body = JSON.stringify(o.body);
  }
  let res;
  try {
    res = await fetch(path, init);
  } catch (e) {
    /* fetch 自己抛（服务没起 / 断网）时没有 status，别让上层报「HTTP 0」 */
    const err = new Error('network');
    err.network = true;
    err.status = 0;
    setConn('offline');
    throw err;
  }
  const text = await res.text();
  let data = null;
  if (text) { try { data = JSON.parse(text); } catch (e) { data = null; } }
  if (!res.ok) {
    const err = new Error((data && data.error) || ('HTTP ' + res.status));
    err.status = res.status;
    err.payload = data;
    throw err;
  }
  return data;
}

function failToast(err) {
  const net = !err || err.network || err.status === 0 || err.status === undefined;
  const msg = net ? t('toast.serverUnreachable') : (err.message || String(err));
  toast('error', t('toast.requestFailed', { msg: msg }));
}

/* ------------------------------------------------------------------ */
/* icons                                                              */
/* ------------------------------------------------------------------ */
const ICON = {
  search: '<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/></svg>',
  chevron: '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m9 6 6 6-6 6"/></svg>',
  folder: '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round"><path d="M3 7.5A2.5 2.5 0 0 1 5.5 5h3.7l2 2.5h7.3A2.5 2.5 0 0 1 21 10v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg>',
  file: '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round"><path d="M6 3h7l5 5v13H6z"/><path d="M13 3v5h5"/></svg>',
  drive: '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round"><rect x="3" y="5" width="18" height="7" rx="2"/><rect x="3" y="12" width="18" height="7" rx="2"/><path d="M7 8.5h.01M7 15.5h.01"/></svg>',
  up: '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 19V5"/><path d="m6 11 6-6 6 6"/></svg>',
  x: '<svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"><path d="M6 6l12 12M18 6 6 18"/></svg>',
  check: '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><path d="m5 12.5 4.5 4.5L19 7"/></svg>',
  alert: '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"><path d="M12 7v7"/><path d="M12 18h.01"/></svg>',
  info: '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="12" cy="12" r="9"/><path d="M12 11v5"/><path d="M12 8h.01"/></svg>',
  logout: '<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M14 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h6a2 2 0 0 0 2-2v-2"/><path d="M18 12H9"/><path d="m15 9 3 3-3 3"/></svg>',
  caret: '<svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="m6 9 6 6 6-6"/></svg>',
  phone: '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="6" y="2" width="12" height="20" rx="2.5"/><path d="M11 18h2"/></svg>',
  user: '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="8" r="3.6"/><path d="M5 20.2c.8-3.6 3.4-5.4 7-5.4s6.2 1.8 7 5.4"/></svg>',
  users: '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><circle cx="9" cy="8.4" r="3.2"/><path d="M3 20c.7-3.3 3-5 6-5s5.3 1.7 6 5"/><path d="M16.2 6.3a3.3 3.3 0 0 1 0 6.2"/><path d="M18.4 15.4c1.8.6 3 2.2 3.4 4.6"/></svg>',
  mega: '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M4 10v4a1 1 0 0 0 1 1h2l5 4V5L7 9H5a1 1 0 0 0-1 1z"/><path d="M16.4 8.6a5 5 0 0 1 0 6.8"/><path d="M19 6a8.5 8.5 0 0 1 0 12"/></svg>',
  tg: '<svg viewBox="0 0 24 24" width="16" height="16" fill="currentColor"><path d="M21.6 4.3 2.9 11.5c-.9.4-.9 1.6.1 1.9l4.5 1.4 1.7 5.3c.3.8 1.3 1 1.9.4l2.5-2.4 4.6 3.4c.7.5 1.7.1 1.9-.7l3-14.6c.2-1-.7-1.7-1.5-1.3z"/></svg>',
  back: '<svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M15 5l-7 7 7 7"/></svg>',
  play: '<svg viewBox="0 0 24 24" width="16" height="16" fill="currentColor"><path d="M8 5.2v13.6L19 12z"/></svg>',
  audio: '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M9 17.5V6l10-2v11.5"/><circle cx="6.5" cy="17.5" r="2.5"/><circle cx="16.5" cy="15.5" r="2.5"/></svg>',
  image: '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="5" width="18" height="14" rx="2.5"/><circle cx="8.5" cy="10" r="1.5"/><path d="m4 17 5-5 4 4 3-2 4 4"/></svg>',
  power: '<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3v8"/><path d="M6.6 7.6a7.4 7.4 0 1 0 10.8 0"/></svg>',
};

/* ------------------------------------------------------------------ */
/* toasts                                                             */
/* ------------------------------------------------------------------ */
function toast(kind, msg) {
  const root = $('#toasts');
  if (!root) return;
  // 同一条消息连续弹多次时只保留一个：一次「未登录」会同时打到
  // /api/chats、/api/messages、/api/state 三条请求，各弹一个就把屏幕
  // 堆满了同样的红条，用户反而看不出真正的原因。重复的只续命。
  const last = root.lastElementChild;
  if (last && last.dataset.kind === (kind || 'info') && last.dataset.msg === msg) {
    if (last._timer) clearTimeout(last._timer);
    last.classList.remove('out');
    last._timer = setTimeout(() => { last.classList.add('out'); setTimeout(() => last.remove(), 200); }, 4600);
    return;
  }
  const el = document.createElement('div');
  el.className = 'toast ' + (kind || 'info');
  el.dataset.kind = kind || 'info';
  el.dataset.msg = msg;
  const ico = kind === 'success' ? ICON.check : kind === 'error' ? ICON.alert : ICON.info;
  el.innerHTML =
    '<span class="t-ico">' + ico + '</span>' +
    '<div class="t-body">' + esc(msg) + '</div>' +
    '<button class="t-close" type="button" aria-label="' + esc(t('common.close')) + '">' + ICON.x + '</button>' +
    '<span class="t-bar"></span>';
  root.appendChild(el);
  while (root.children.length > 4) root.removeChild(root.firstChild);
  let timer = setTimeout(dismiss, 4600);
  el._timer = timer;
  function dismiss() {
    clearTimeout(timer);
    el.classList.add('out');
    setTimeout(() => el.remove(), 200);
  }
  el.querySelector('.t-close').addEventListener('click', dismiss);
}

/* ------------------------------------------------------------------ */
/* theme & language                                                   */
/* ------------------------------------------------------------------ */
function applyTheme(theme, persist) {
  const next = theme === 'light' ? 'light' : 'dark';
  Store.theme = next;
  document.documentElement.dataset.theme = next;
  const meta = $('meta[name="color-scheme"]');
  if (meta) meta.setAttribute('content', next === 'dark' ? 'dark light' : 'light dark');
  if (persist !== false) { try { localStorage.setItem('tdl.theme', next); } catch (e) { /* ignore */ } }
  const btn = $('#themeBtn');
  if (btn) {
    const label = next === 'dark' ? t('topbar.theme.toLight') : t('topbar.theme.toDark');
    btn.title = label;
    btn.setAttribute('aria-label', label);
  }
}

function applyLang(lang, persist) {
  const next = (I18N[lang] ? lang : 'zh-CN');
  Store.lang = next;
  document.documentElement.lang = next;
  if (persist !== false) { try { localStorage.setItem('tdl.lang', next); } catch (e) { /* ignore */ } }
  applyStaticI18n();
  renderChrome();
  /* 整屏弹窗（会话文件选择）开着时不能重绘下面的视图，否则视图和弹窗错位 */
  if (!Modal.full) renderView();
  if (Modal.kind === 'login') paintLogin();
  if (Modal.kind === 'fs') paintFs();
  if (Modal.kind === 'files') repaintFilesModal();
  if (Store.accountMenu) renderAccountMenu();
}

function applyStaticI18n() {
  $$('[data-i18n]').forEach((el) => { el.textContent = t(el.dataset.i18n); });
  $$('[data-i18n-title]').forEach((el) => { el.title = t(el.dataset.i18nTitle); });
  $$('[data-i18n-ph]').forEach((el) => { el.placeholder = t(el.dataset.i18nPh); });
}

/* ------------------------------------------------------------------ */
/* modal                                                              */
/* ------------------------------------------------------------------ */
const Modal = { el: null, kind: '', full: false, opener: null, onClose: null };

function openModal(opts) {
  closeModal();
  Modal.kind = opts.kind || '';
  Modal.full = !!opts.full;
  Modal.opener = document.activeElement;
  Modal.onClose = opts.onClose || null;
  const wrap = document.createElement('div');
  /* full：整屏视图（会话文件选择那种聊天界面），不要弹窗的圆角和内边距 */
  wrap.className = 'modal-backdrop' + (opts.full ? ' is-full' : '');
  wrap.innerHTML =
    '<div class="modal' + (opts.wide ? ' wide' : '') + (opts.full ? ' is-full' : '') + '" role="dialog" aria-modal="true"' +
      (opts.full && opts.title ? ' aria-label="' + esc(opts.title) + '"' : '') + '>' +
      (opts.full ? '' :
        '<div class="modal-head">' +
          '<div><h2>' + esc(opts.title || '') + '</h2>' + (opts.sub ? '<p>' + esc(opts.sub) + '</p>' : '') + '</div>' +
          '<button class="icon-btn modal-close" type="button" data-act="closeModal" title="' + esc(t('common.close')) + '">' + ICON.x + '</button>' +
        '</div>') +
      '<div class="modal-body" id="modalBody">' + (opts.body || '') + '</div>' +
      (opts.foot ? '<div class="modal-foot" id="modalFoot">' + opts.foot + '</div>' : '') +
    '</div>';
  $('#modalRoot').appendChild(wrap);
  Modal.el = wrap;
  wrap.addEventListener('mousedown', (e) => { if (e.target === wrap) closeModal(); });
  const focusable = opts.full ? wrap.querySelector('.tg-back')
    : wrap.querySelector('input, textarea') || wrap.querySelector('.modal-foot .btn-primary') ||
      wrap.querySelector('.modal-body .btn-primary') || wrap.querySelector('.modal-close');
  if (focusable) setTimeout(() => focusable.focus(), 30);
  return wrap;
}

function closeModal() {
  if (!Modal.el) return;
  const opener = Modal.opener;
  const cb = Modal.onClose;
  Modal.el.remove();
  Modal.el = null;
  Modal.kind = '';
  Modal.full = false;
  Modal.onClose = null;
  Store.login.open = false;
  if (cb) cb();
  if (opener && opener.focus && document.contains(opener)) opener.focus();
}

/* ------------------------------------------------------------------ */
/* chrome                                                             */
/* ------------------------------------------------------------------ */
function renderChrome() {
  const v = Store.view;
  $$('#nav .nav-item').forEach((b) => b.classList.toggle('is-active', b.dataset.nav === v));
  $('#pageTitle').textContent = t('page.' + v + '.title');
  $('#pageSub').textContent = t('page.' + v + '.sub');
  applyTheme(Store.theme, false);
  renderAccount();
  renderConn();
  const st = Store.state;
  if (st) {
    $('#sideVersion').textContent = st.version || '—';
    $('#sideNamespace').textContent = (st.config && st.config.namespace) || 'default';
  }
  const toggle = $('#themeBtn');
  if (toggle) toggle.title = Store.theme === 'dark' ? t('topbar.theme.toLight') : t('topbar.theme.toDark');
}

function renderConn() {
  const chip = $('#connChip');
  const text = $('#connText');
  if (!chip || !text) return;
  chip.dataset.state = Store.conn;
  text.textContent = t('topbar.conn.' + Store.conn);
}

function setConn(state) {
  if (Store.conn === state) return;
  Store.conn = state;
  renderConn();
  applyOfflineGates();
}

function renderAccount() {
  const box = $('#account');
  if (!box) return;
  const st = Store.state;
  const user = st && st.loggedIn && st.user ? st.user : null;
  const now = Date.now();
  const quitArmed = !!Store.quitArmed && now - Store.quitArmed < 4000;
  if (!user) {
    /* 未登录时也要能退出程序。账号菜单只在登录后渲染，而浏览器模式下
       关标签页不会结束进程——不给这个按钮，用户就只剩任务管理器一条路。 */
    box.innerHTML =
      '<button class="btn btn-primary btn-sm account-btn" type="button" data-act="openLogin">' +
        ICON.tg + '<span>' + esc(t('topbar.account.login')) + '</span>' +
      '</button>' +
      '<button class="icon-btn danger" type="button" data-act="quitApp" title="' +
        esc(quitArmed ? t('topbar.account.quitConfirm') : t('topbar.account.quit')) + '" aria-label="' +
        esc(quitArmed ? t('topbar.account.quitConfirm') : t('topbar.account.quit')) + '">' +
        ICON.power + '</button>';
    return;
  }
  const logoutArmed = !!Store.logoutArmed && now - Store.logoutArmed < 4000;
  const name = user.firstName || user.username || String(user.id || '');
  const sub = user.username ? '@' + user.username : String(user.id || '');
  box.innerHTML =
    '<button class="account-btn" type="button" data-act="toggleAccountMenu" aria-haspopup="menu">' +
      '<span class="avatar">' + esc(initialOf(name)) + '</span>' +
      '<span class="account-name">' + esc(name) + '</span>' +
      '<span class="account-caret">' + ICON.caret + '</span>' +
    '</button>' +
    '<div class="account-menu" id="accountMenu" hidden>' +
      '<div class="meta"><b>' + esc(name) + '</b><span>' + esc(sub) + '</span></div>' +
      '<div class="row"><span>' + esc(t('topbar.account.version')) + '</span><b>' + esc((st && st.version) || '—') + '</b></div>' +
      '<div class="row"><span>' + esc(t('topbar.account.dataDir')) + '</span><b title="' + esc((st && st.dataDir) || '') + '">' + esc((st && st.dataDir) || '—') + '</b></div>' +
      /* 退出登录会删掉服务端的 session，误点一下就得重新扫码：两步确认 */
      '<button class="menu-item danger" type="button" data-act="logout">' + ICON.logout + '<span>' +
        esc(logoutArmed ? t('topbar.account.logoutConfirm') : t('topbar.account.logout')) + '</span></button>' +
      '<button class="menu-item danger" type="button" data-act="quitApp">' + ICON.power + '<span>' +
        esc(quitArmed ? t('topbar.account.quitConfirm') : t('topbar.account.quit')) + '</span></button>' +
    '</div>';
  if (Store.accountMenu) {
    const menu = $('#accountMenu');
    if (menu) menu.hidden = false;
  }
}

function renderAccountMenu() {
  const menu = $('#accountMenu');
  if (!menu) return;
  menu.hidden = !Store.accountMenu;
}

/* ------------------------------------------------------------------ */
/* router                                                             */
/* ------------------------------------------------------------------ */
const VIEWS = ['download', 'chats', 'upload', 'settings', 'doctor'];

function route() {
  const raw = (location.hash || '').replace(/^#\/?/, '').split('?')[0];
  const view = VIEWS.indexOf(raw) >= 0 ? raw : 'download';
  if (view !== Store.view || !$('#view').dataset.rendered) {
    if (!leaveSettingsIfDirty(view)) { location.hash = '#/' + Store.view; return; }
    Store.view = view;
    renderChrome();
    renderView();
  }
  $('#view').scrollTop = 0;
  if (view === 'doctor' && !(Store.checks || []).length && !Store.doctorRunning) runDoctor();
}

/* 离开设置页时如果有未保存的输入，先问一句（点两次导航才放行） */
function leaveSettingsIfDirty(view) {
  if (Store.view !== 'settings' || view === 'settings' || !Store.settingsDirty) {
    Store.leaveArmed = 0;
    return true;
  }
  const now = Date.now();
  if (Store.leaveArmed && now - Store.leaveArmed < 5000) { Store.leaveArmed = 0; return true; }
  Store.leaveArmed = now;
  toast('info', t('settings.leaveWarn'));
  return false;
}

function go(view) {
  if (VIEWS.indexOf(view) < 0) return;
  if (!leaveSettingsIfDirty(view)) return;
  if (('#' + '/' + view) === location.hash) { Store.view = view; renderView(); return; }
  location.hash = '#/' + view;
}

/* ------------------------------------------------------------------ */
/* view dispatch                                                      */
/* ------------------------------------------------------------------ */
function renderView() {
  const view = $('#view');
  if (!view) return;
  const v = Store.view;
  $$('#nav .nav-item').forEach((b) => b.classList.toggle('is-active', b.dataset.nav === v));
  const title = $('#pageTitle'), sub = $('#pageSub');
  if (title) title.textContent = t('page.' + v + '.title');
  if (sub) sub.textContent = t('page.' + v + '.sub');
  view.classList.toggle('no-scroll', v === 'chats');
  view.dataset.rendered = '1';
  if (v === 'download') view.innerHTML = viewDownload();
  else if (v === 'chats') view.innerHTML = viewChats();
  else if (v === 'upload') view.innerHTML = viewUpload();
  else if (v === 'settings') view.innerHTML = viewSettings();
  else if (v === 'doctor') view.innerHTML = viewDoctor();
  if (v === 'chats') afterChats();
  if (v === 'doctor') afterDoctor();
}

/* ------------------------------------------------------------------ */
/* download view                                                      */
/* ------------------------------------------------------------------ */
function emptyArt() {
  return '<div class="empty-art">' +
    '<svg viewBox="0 0 240 160" fill="none" aria-hidden="true">' +
      '<defs>' +
        '<linearGradient id="eaP" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#8ad9f8"/><stop offset="1" stop-color="#2aabee"/></linearGradient>' +
        '<linearGradient id="eaT" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#2aabee" stop-opacity=".18"/><stop offset="1" stop-color="#2aabee" stop-opacity=".03"/></linearGradient>' +
        '<radialGradient id="eaG" cx=".5" cy=".5" r=".5"><stop offset="0" stop-color="#2aabee" stop-opacity=".13"/><stop offset="1" stop-color="#2aabee" stop-opacity="0"/></radialGradient>' +
      '</defs>' +
      '<rect x="34" y="26" width="172" height="112" fill="url(#eaG)"/>' +
      '<ellipse cx="118" cy="147" rx="54" ry="6.5" fill="#2aabee" opacity=".13"/>' +
      '<g transform="rotate(-8 108 84)"><rect x="78" y="60" width="58" height="44" rx="9" fill="var(--surface-2)" stroke="#2aabee" stroke-opacity=".2"/></g>' +
      '<g transform="rotate(5 144 82)">' +
        '<rect x="110" y="52" width="66" height="50" rx="9" fill="var(--surface-2)" stroke="#2aabee" stroke-opacity=".34"/>' +
        '<rect x="120" y="65" width="36" height="3.6" rx="1.8" fill="#2aabee" opacity=".42"/>' +
        '<rect x="120" y="74" width="46" height="3.6" rx="1.8" fill="#2aabee" opacity=".24"/>' +
        '<rect x="120" y="83" width="27" height="3.6" rx="1.8" fill="#2aabee" opacity=".24"/>' +
      '</g>' +
      '<path d="M72 104h22l7 9h40l7-9h22v22a10 10 0 0 1-10 10H82a10 10 0 0 1-10-10z" fill="url(#eaT)" stroke="#2aabee" stroke-opacity=".52" stroke-width="1.7" stroke-linejoin="round"/>' +
      '<path d="M73.5 111.5h95" stroke="#2aabee" stroke-opacity=".16"/>' +
      '<path d="M184 46c-6 18-15 33-28 46" stroke="#2aabee" stroke-opacity=".55" stroke-width="1.8" stroke-linecap="round" stroke-dasharray="2 6"/>' +
      '<path d="M205 20 158 40l18 7 7 18z" fill="url(#eaP)"/>' +
      '<path d="M205 20 176 47v17z" fill="#2aabee" opacity=".5"/>' +
      '<circle cx="56" cy="52" r="2.2" fill="#2aabee" opacity=".4"/>' +
      '<circle cx="66" cy="30" r="1.5" fill="#2aabee" opacity=".3"/>' +
      '<circle cx="206" cy="112" r="1.9" fill="#2aabee" opacity=".3"/>' +
    '</svg></div>';
}

function viewDownload() {
  const f = Store.form;
  const files = f.files.map((p, i) =>
    '<span class="chip" title="' + esc(p) + '">' + ICON.file + '<span>' + esc(p.split(/[\\/]/).pop()) + '</span>' +
      '<button class="x" type="button" data-act="dropFile" data-idx="' + i + '" title="' + esc(t('common.remove')) + '">' + ICON.x + '</button></span>'
  ).join('');
  const tasks = taskAreaHTML();

  return '<div class="page">' +
    '<section class="card"><div class="card-body">' +
      '<div class="form-grid">' +
        '<div class="field">' +
          '<label for="urlInput">' + esc(t('download.urls.label')) + '</label>' +
          '<textarea id="urlInput" class="textarea url-input" data-bind="form.urls" spellcheck="false" ' +
            'placeholder="' + esc(t('download.urls.placeholder')) + '">' + esc(f.urls) + '</textarea>' +
          '<div class="field-hint">' + esc(t('download.urls.hint')) + '</div>' +
          '<div class="file-tags">' + files + '</div>' +
        '</div>' +
        '<div class="field">' +
          '<label for="dirInput">' + esc(t('download.dir.label')) + '</label>' +
          '<div class="dir-line">' +
            '<input id="dirInput" class="input" data-bind="form.dir" spellcheck="false" value="' + esc(f.dir) + '" placeholder="' + esc(t('download.dir.placeholder')) + '">' +
            '<button class="btn" type="button" data-act="pickDir">' + ICON.folder + esc(t('common.browse')) + '</button>' +
            '<button class="btn" type="button" data-act="addJson" title="' + esc(t('download.files.add')) + '">' + ICON.file + esc(t('download.files.add')) + '</button>' +
          '</div>' +
        '</div>' +
        '<button class="adv-toggle" type="button" data-act="toggleAdv" aria-expanded="' + (f.advOpen ? 'true' : 'false') + '">' +
          '<span class="chev">' + ICON.chevron + '</span><span>' + esc(t('download.advanced')) + '</span>' +
          '<span class="hint-line" style="margin-left:auto">' + esc(t('download.advanced.hint')) + '</span>' +
        '</button>' +
        '<div class="adv-grid" id="advGrid"' + (f.advOpen ? '' : ' hidden') + '>' +
          '<div class="field"><label>' + esc(t('download.include')) + '</label>' +
            '<input class="input" data-bind="form.include" value="' + esc(f.include) + '" placeholder="' + esc(t('download.include.ph')) + '"></div>' +
          '<div class="field"><label>' + esc(t('download.exclude')) + '</label>' +
            '<input class="input" data-bind="form.exclude" value="' + esc(f.exclude) + '" placeholder="' + esc(t('download.exclude.ph')) + '"></div>' +
          '<div class="field"><label>' + esc(t('download.threads')) + '</label>' +
            '<input class="input" type="number" min="1" max="64" data-bind="form.threads" value="' + esc(f.threads) + '"></div>' +
          '<div class="field"><label>' + esc(t('download.limit')) + '</label>' +
            '<input class="input" type="number" min="1" max="64" data-bind="form.limit" value="' + esc(f.limit) + '"></div>' +
          '<div class="adv-checks span2">' +
            switchHTML('form.skipSame', f.skipSame, t('download.skipSame')) +
            switchHTML('form.rewriteExt', f.rewriteExt, t('download.rewriteExt')) +
            switchHTML('form.group', f.group, t('download.group')) +
            switchHTML('form.desc', f.desc, t('download.desc')) +
            switchHTML('form.takeout', f.takeout, t('download.takeout')) +
          '</div>' +
        '</div>' +
        '<div class="form-actions">' +
          '<button class="btn btn-primary" type="button" data-act="startDownload">' + esc(t('download.start')) + '</button>' +
          '<span class="hint-line" id="startHint"></span>' +
        '</div>' +
      '</div>' +
    '</div></section>' +
    '<section class="card">' +
      '<div class="card-head"><h2>' + esc(t('download.tasks.title')) + '</h2>' +
        '<span class="sub" id="taskCount">' + esc(t('download.tasks.count', { n: Store.tasks.length })) + '</span></div>' +
      '<div class="card-body tight" id="taskArea">' + tasks + '</div>' +
    '</section>' +
  '</div>';
}

function switchHTML(bind, checked, label) {
  return '<label class="switch"><input type="checkbox" data-bind="' + bind + '"' + (checked ? ' checked' : '') + '>' +
    '<span class="track"></span><span class="switch-label">' + esc(label) + '</span></label>';
}

function taskAreaHTML() {
  if (!Store.tasks.length) {
    return '<div class="empty">' + emptyArt() +
      '<h3>' + esc(t('download.empty.title')) + '</h3>' +
      '<p>' + esc(t('download.empty.desc')) + '</p></div>';
  }
  return '<div class="task-list" id="taskList">' + Store.tasks.map(taskCardHTML).join('') + '</div>';
}

function statusClass(s) {
  return ['queued', 'running', 'done', 'error', 'canceled'].indexOf(s) >= 0 ? s : 'queued';
}

/* ------------------------------------------------------------------ */
/* 本地文件缩略图                                                      */
/* ------------------------------------------------------------------ */
const IMAGE_EXTS = ['jpg', 'jpeg', 'png', 'gif', 'webp', 'bmp'];
const VIDEO_EXTS = ['mp4', 'm4v', 'mov', 'webm', 'mkv', 'avi', 'flv', 'ts', '3gp'];

/* previewKind 按扩展名判断能不能给缩略图：image / video / 空 */
function previewKind(p) {
  const ext = String(p || '').split('.').pop().toLowerCase();
  if (IMAGE_EXTS.indexOf(ext) >= 0) return 'image';
  if (VIDEO_EXTS.indexOf(ext) >= 0) return 'video';
  return '';
}

/* isAbsPath：后端 /api/thumb、/api/raw 都要求绝对路径（filepath.IsAbs），
   相对路径直接 400。以前用 task.dir + fl.name 拼，dir 为空时拼出来是相对路径。 */
function isAbsPath(p) {
  const s = String(p || '');
  return /^([A-Za-z]:[\\/]|[\\/]{2}|\/)/.test(s);
}

/* 同时存在的 <video preload="metadata"> 上限：每个都会打一发 Range 请求，
   展开一个 200 条的任务就是 200 发。超出的用静态播放字形占位。 */
const VIDEO_THUMB_BUDGET = 12;

/* fileThumbHTML 生成一个小缩略图；不是图片/视频、或没有绝对路径就返回空串，
   调用方据此决定要不要留格子。allowVideo=false 时视频只给静态字形。 */
function fileThumbHTML(path, size, allowVideo) {
  const p = String(path || '');
  if (!isAbsPath(p)) return '';
  const kind = previewKind(p);
  if (!kind) return '';
  const q = 'path=' + encodeURIComponent(p);
  if (kind === 'image') {
    return '<span class="thumb"><img src="/api/thumb?w=' + size + '&' + q + '" alt="" loading="lazy" decoding="async" ' +
      'onerror="this.parentNode.classList.add(\'is-empty\')"></span>';
  }
  if (allowVideo === false) {
    return '<span class="thumb is-video is-placeholder"><span class="play"></span></span>';
  }
  // 视频交给 Chromium 自己解码，#t=0.1 让它在 0.1 秒处渲染出首帧（否则常是黑屏）
  return '<span class="thumb is-video"><video src="/api/raw?' + q + '#t=0.1" preload="metadata" muted playsinline></video>' +
    '<span class="play"></span></span>';
}

/* taskFilesOpen：≤20 个文件默认展开；用户手动收起/展开的以 collapsed/expanded 为准 */
function taskFilesOpen(task, fileCount) {
  const id = task && task.id;
  if (!id || !fileCount) return false;
  if (Store.collapsed.has(id)) return false;
  if (Store.expanded.has(id)) return true;
  return fileCount <= 20;
}

function taskCardHTML(task) {
  const st = statusClass(task.status);
  const files = (task.files || []).slice(0, 200);
  const open = taskFilesOpen(task, files.length);
  const kind = t('task.kind.' + (task.kind || 'download'));
  const p = pct(task);
  const pTitle = pctTitle(task);
  const metrics = [];
  if (task.status === 'running' || task.status === 'queued') {
    metrics.push('<span>' + esc(t('task.speed')) + ' <b>' + esc(fmtSpeed(task.speed || 0)) + '</b></span>');
    metrics.push('<span>' + esc(t('task.eta')) + ' <b>' + esc(fmtDur(task.etaSec || 0)) + '</b></span>');
  }
  const itTotal = task.itemsTotal || 0;
  const itDone = task.itemsDone || 0;
  metrics.push('<span title="' + esc(itTotal && itDone < itTotal ? t('task.itemsPartial', { done: itDone, total: itTotal }) : '') + '">' +
    esc(t('task.items', { done: itDone, total: itTotal })) + '</span>');
  metrics.push('<span><b>' + esc(fmtBytes(task.doneBytes || 0)) + '</b> / ' + esc(fmtBytes(task.totalBytes || 0)) + '</span>');
  if (task.finishedAt && task.createdAt) {
    const el = (new Date(task.finishedAt) - new Date(task.createdAt)) / 1000;
    if (el > 0) metrics.push('<span>' + esc(t('task.elapsed')) + ' <b>' + esc(fmtDur(el)) + '</b></span>');
  }
  if (task.resumed) metrics.push('<span class="badge plain">' + esc(t('task.resumed')) + '</span>');
  if (st === 'done' && itTotal > 0 && itDone < itTotal) {
    metrics.push('<span class="badge error">' + esc(t('task.partialBadge', { n: itTotal - itDone })) + '</span>');
  }

  let videoBudget = VIDEO_THUMB_BUDGET;
  const filesHTML = files.length
    ? '<div class="task-files">' + files.map((fl) => {
        const fp = fl.size > 0 ? Math.min(100, (fl.done || 0) / fl.size * 100) : (fl.status === 'done' ? 100 : 0);
        // 只有下完的文件才保证已在本地，未完成的给缩略图只会是空框
        const kindOf = fl.status === 'done' ? previewKind(fl.path || '') : '';
        let th = '';
        if (kindOf === 'image') th = fileThumbHTML(fl.path, 34);
        else if (kindOf === 'video') {
          videoBudget--;
          th = fileThumbHTML(fl.path, 34, videoBudget >= 0);
        }
        const path = fl.path ? String(fl.path) : '';
        const rowAttrs = path
          ? ' role="button" tabindex="0" data-act="openPath" data-mode="file" data-path="' + esc(path) + '"' +
            ' title="' + esc(t('task.openFile') + '：' + path) + '"'
          : '';
        const row = '<div class="file-row' + (th ? ' has-thumb' : '') + ' ' + statusClass(fl.status) + '"' + rowAttrs + '>' +
          th +
          '<div class="file-name" title="' + esc(fl.name) + '">' + esc(fl.name) +
            (path ? '<span class="file-path" style="display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;color:var(--faint);font-size:12px">' +
              esc(path) + '</span>' : '') + '</div>' +
          '<div class="mini-bar"><i style="width:' + fp.toFixed(1) + '%"></i></div>' +
          '<div class="file-size">' + esc(fmtBytes(fl.size || 0)) + '</div>' +
        '</div>';
        // 颜色/字号/内边距/按钮间距全部交给 style.css 的 .file-err：
        // 这里原先内联了 color:var(--err)，它在亮色 --surface-2 上只有 3.00:1，
        // 逼得样式表用 !important 才能改成 --err-ink（5.45/5.65）。内联样式去掉，
        // 样式表也就不需要 !important 了。
        const err = fl.err
          ? '<div class="file-err">' +
              esc(fl.err) +
              '<button class="btn btn-sm btn-ghost" type="button" data-act="copyError" data-msg="' + esc(fl.err) + '">' +
                esc(t('task.copyError')) + '</button></div>'
          : '';
        return err ? '<div class="file-item">' + row + err + '</div>' : row;
      }).join('') + '</div>'
    : '<div class="task-files"><div class="file-row"><div class="file-name">' + esc(t('task.noFiles')) + '</div><div></div><div></div></div></div>';

  const exportFile = task.kind === 'export' && files.length && files[0].path ? files[0] : null;
  const canRetry = (st === 'error' || st === 'canceled') && !!(Store.lastDownload && Store.lastDownload.byId[task.id]);

  return '<article class="task is-' + st + '" data-task-id="' + esc(task.id) + '">' +
    '<div class="task-top">' +
      '<div class="task-main">' +
        '<div class="task-title"><span class="kind-tag">' + esc(kind) + '</span>' + esc(task.title || task.id) + '</div>' +
        '<div class="task-sub">' +
          (task.dir ? '<span class="path" title="' + esc(task.dir) + '">' + esc(task.dir) + '</span>' : '') +
          '<span>' + esc(t('task.created', { time: fmtDateTime(task.createdAt) })) + '</span>' +
        '</div>' +
      '</div>' +
      '<div class="task-actions">' +
        '<span class="badge ' + st + '">' + esc(t('task.status.' + st)) + '</span>' +
        (task.dir ? '<button class="btn btn-sm btn-ghost" type="button" data-act="openPath" data-mode="dir" data-path="' +
          esc(task.dir) + '" title="' + esc(task.dir) + '">' + ICON.folder + esc(t('task.openDir')) + '</button>' : '') +
        (exportFile ? '<button class="btn btn-sm btn-ghost" type="button" data-act="openPath" data-mode="file" data-path="' +
          esc(exportFile.path) + '" title="' + esc(exportFile.path) + '">' + ICON.file + esc(t('task.openArtifact')) + '</button>' : '') +
        (canRetry ? '<button class="btn btn-sm" type="button" data-act="retryTask" data-id="' + esc(task.id) + '">' +
          esc(t('task.retry')) + '</button>' : '') +
        (task.status === 'running' || task.status === 'queued'
          ? '<button class="btn btn-sm" type="button" data-act="cancelTask" data-id="' + esc(task.id) + '">' + esc(t('task.cancel')) + '</button>'
          : '<button class="btn btn-sm btn-ghost" type="button" data-act="removeTask" data-id="' + esc(task.id) + '">' +
            esc(Store.removeArmed.id === task.id ? t('task.removeConfirm') : t('task.remove')) + '</button>') +
        (files.length ? '<button class="btn btn-sm btn-ghost btn-icon" type="button" data-act="toggleFiles" data-id="' + esc(task.id) + '" title="' +
          esc(open ? t('task.hideFiles') : t('task.showFiles')) + '" aria-expanded="' + (open ? 'true' : 'false') + '">' +
          '<span style="transform:rotate(' + (open ? 90 : 0) + 'deg);display:block">' + ICON.chevron + '</span></button>' : '') +
      '</div>' +
    '</div>' +
    '<div class="task-body">' +
      '<div class="bar"' + (pTitle ? ' title="' + esc(pTitle) + '"' : '') + '><i style="width:' + p.toFixed(1) + '%"></i></div>' +
      '<div class="task-metrics">' + metrics.join('') + '</div>' +
      (exportFile ? '<div class="task-artifact" title="' + esc(exportFile.path) + '" style="margin-top:8px;word-break:break-all">' +
        '<span class="hint-line">' + esc(t('task.artifactPath')) + '</span> <span class="mono">' + esc(exportFile.path) + '</span></div>' : '') +
      (task.error ? '<div class="task-err">' + esc(t('task.error')) + ': ' + esc(task.error) +
        '<button class="btn btn-sm btn-ghost" type="button" data-act="copyError" data-msg="' + esc(task.error) + '" style="margin-left:8px">' +
          esc(t('task.copyError')) + '</button></div>' : '') +
    '</div>' +
    (open ? filesHTML : '') +
  '</article>';
}

function refreshTaskArea() {
  const area = $('#taskArea');
  if (!area) return;
  const scroll = area.scrollTop;
  area.innerHTML = taskAreaHTML();
  area.scrollTop = scroll;
  const c = $('#taskCount');
  if (c) c.textContent = t('download.tasks.count', { n: Store.tasks.length });
  const ut = $('#uploadTaskArea');
  if (ut) ut.innerHTML = uploadTaskAreaHTML();
  applyOfflineGates();
}

/* ------------------------------------------------------------------ */
/* chats view                                                         */
/* ------------------------------------------------------------------ */
const ROW_H = 64;

function chatTypeClass(type) {
  return 't-' + (['private', 'group', 'channel'].indexOf(type) >= 0 ? type : 'unknown');
}

/* chat tiles carry the dialog type glyph, not an initial */
function chatIco(type, id) {
  const glyph = type === 'group' ? ICON.users : type === 'channel' ? ICON.mega : type === 'private' ? ICON.user : ICON.info;
  return '<span class="chat-ico ' + chatTypeClass(type) + '">' + glyph + avatarHTML(id) + '</span>';
}

/* ------------------------------------------------------------------ */
/* 头像 / 缩略图加载失败（后端：404 = 真的没有；401/5xx/网络 = 可重试）        */
/* ------------------------------------------------------------------ */
const MEDIA_RETRY_DELAYS = [600, 1800, 4500];
const MediaFail = { streak: 0, bannerShown: false };

function isMediaSrc(src) {
  return src.indexOf('/api/avatar') === 0 || src.indexOf('/api/msgthumb') === 0;
}

function bumpMediaFail() {
  MediaFail.streak++;
  /* 零星 404 不算事；连着失败很多次说明后端或网络出问题了，只报一次 */
  if (MediaFail.streak >= 12 && !MediaFail.bannerShown) {
    MediaFail.bannerShown = true;
    toast('error', t('toast.mediaFailed'));
  }
}

function resetMediaFail() {
  if (!MediaFail.streak) return;
  MediaFail.streak = 0;
  MediaFail.bannerShown = false;
}

/* <img> 的 error 事件不带 HTTP 状态码，所以补一发 HEAD 探一下：
   404 → 真的没有头像/缩略图，直接退化成字形，不重试；
   401/5xx/网络抛错 → 传输失败，按退避重试。 */
function probeMediaStatus(src) {
  try {
    return fetch(src, { method: 'HEAD', credentials: 'same-origin', cache: 'no-store' })
      .then((r) => r.status, () => 0);
  } catch (e) { return Promise.resolve(0); }
}

function scheduleMediaRetry(img, src) {
  const n = parseInt(img.dataset.retry || '0', 10);
  if (n >= MEDIA_RETRY_DELAYS.length) return false;
  img.dataset.src = src;
  img.dataset.retry = String(n + 1);
  setTimeout(() => {
    if (!document.contains(img)) return;
    img.src = src + (src.indexOf('?') >= 0 ? '&' : '?') + 'r=' + (n + 1);
  }, MEDIA_RETRY_DELAYS[n]);
  return true;
}

/* avatarHTML 把真实头像叠在类型字形上；没有头像时 img 自己消失，只剩字形 */
function avatarHTML(id) {
  if (id === undefined || id === null || id === '') return '';
  return '<img class="chat-ava" src="/api/avatar?chat=' + encodeURIComponent(id) + '" alt="" loading="lazy" decoding="async">';
}

function filteredChats() {
  const q = Store.chats.query.trim().toLowerCase();
  const list = Store.chats.list || [];
  if (!q) return list;
  return list.filter((c) => {
    const hay = [c.title, c.username, String(c.id)].join(' ').toLowerCase();
    return hay.indexOf(q) >= 0;
  });
}

function chatRowHTML(chat) {
  const sel = Store.chats.selected && Store.chats.selected.id === chat.id ? ' is-active' : '';
  return '<button class="chat-row' + sel + '" type="button" data-act="selectChat" data-id="' + esc(chat.id) + '">' +
    chatIco(chat.type, chat.id) +
    '<span class="meta"><span class="t">' + esc(chat.title || String(chat.id)) + '</span>' +
      '<span class="u">' + (chat.username ? '@' + esc(chat.username) : esc(t('chats.type.' + (chat.type || 'unknown')))) + '</span></span>' +
    '<span class="id">' + esc(chat.id) + '</span>' +
  '</button>';
}

function skeletonHTML() {
  let out = '<div class="skel-wrap">';
  for (let i = 0; i < 9; i++) {
    out += '<div class="skel-row"><span class="skel circle"></span>' +
      '<span style="flex:1;display:flex;flex-direction:column;gap:7px">' +
      '<span class="skel line w1"></span><span class="skel line w2"></span></span></div>';
  }
  return out + '</div>';
}

function chatsListHTML() {
  if (Store.chats.loading && !Store.chats.loaded) {
    return '<div class="chats-loading"><div class="stage-line" style="padding:14px 16px"><span class="spinner"></span>' +
      '<span>' + esc(t('chats.loading')) + '</span></div>' +
      '<div class="hint-line" style="padding:0 16px 8px">' + esc(t('chats.loadingHint')) + '</div>' +
      skeletonHTML() + '</div>';
  }
  if (Store.chats.error && !Store.chats.list.length) {
    return '<div class="empty" style="padding-top:56px"><p>' + esc(t('chats.error')) + '</p>' +
      '<p class="hint-line">' + esc(Store.chats.error) + '</p>' +
      '<button class="btn" type="button" data-act="refreshChats">' + esc(t('common.retry')) + '</button></div>';
  }
  return '<div class="vlist" id="vlist"><div class="vlist-spacer" style="height:0"></div><div class="vlist-rows" id="vrows"></div></div>';
}

function viewChats() {
  const list = filteredChats();
  const sel = Store.chats.selected;
  const cached = cachedLabel();
  return '<div class="page" style="height:100%">' +
    '<div class="chats-layout">' +
      '<section class="card chats-panel">' +
        '<div class="chats-toolbar">' +
          '<div class="search-box">' + ICON.search +
            '<input class="input" id="chatSearch" data-bind="chats.query" placeholder="' + esc(t('chats.search.placeholder')) + '" value="' + esc(Store.chats.query) + '">' +
          '</div>' +
          '<button class="btn btn-sm" type="button" data-act="refreshChats">' + esc(t('chats.refresh')) + '</button>' +
        '</div>' +
        '<div class="chats-meta"><span id="chatCount">' + esc(t('chats.count', { n: list.length })) + '</span><span id="chatCached">' + esc(cached) + '</span></div>' +
        chatsListHTML() +
      '</section>' +
      '<aside class="card chats-side" id="chatSide">' + chatSideHTML(sel) + '</aside>' +
    '</div></div>';
}

function dateStr(d) {
  const p = (n) => (n < 10 ? '0' + n : String(n));
  return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate());
}

function chatSideHTML(sel) {
  if (!sel) {
    return '<div class="empty" style="padding-top:80px">' + emptyArt() +
      '<p>' + esc(t('chats.select')) + '</p></div>';
  }
  const defFrom = new Date(Date.now() - 7 * 86400000);
  const topics = (sel.topics || []).map((x) => '<span class="chip plain">' + esc(x.title) + '</span>').join(' ');
  return '<div class="chat-head">' +
      chatIco(sel.type, sel.id) +
      '<div style="min-width:0"><h2>' + esc(sel.title || String(sel.id)) + '</h2>' +
        '<div class="u">' + esc(t('chats.type.' + (sel.type || 'unknown'))) + (sel.username ? ' · @' + esc(sel.username) : '') + '</div></div>' +
    '</div>' +
    '<div class="export-block">' +
      '<h3>' + esc(t('chats.files.title')) + '</h3>' +
      '<p>' + esc(t('chats.files.hint')) + '</p>' +
      '<button class="btn btn-primary" style="width:100%" type="button" data-act="openChatFiles">' + esc(t('chats.files.open')) + '</button>' +
    '</div>' +
    '<div class="export-block">' +
      '<dl class="kv">' +
        '<dt>' + esc(t('chats.detail.id')) + '</dt><dd class="mono">' + esc(sel.id) + '</dd>' +
        '<dt>' + esc(t('chats.detail.username')) + '</dt><dd>' + esc(sel.username ? '@' + sel.username : t('common.none')) + '</dd>' +
        '<dt>' + esc(t('chats.detail.type')) + '</dt><dd>' + esc(t('chats.type.' + (sel.type || 'unknown'))) + '</dd>' +
        (topics ? '<dt>' + esc(t('chats.detail.topics')) + '</dt><dd>' + topics + '</dd>' : '') +
      '</dl>' +
    '</div>' +
    '<div class="export-block">' +
      '<h3>' + esc(t('chats.export.last')) + '</h3>' +
      '<p>' + esc(t('chats.export.lastHint')) + '</p>' +
      '<div class="export-row">' +
        '<input class="input" type="number" min="1" max="100000" id="exportLast" value="100" style="max-width:120px">' +
        '<span class="hint-line">' + esc(t('chats.export.count')) + '</span>' +
        '<button class="btn btn-primary" style="margin-left:auto" type="button" data-act="exportLast">' + esc(t('chats.export.create')) + '</button>' +
      '</div>' +
    '</div>' +
    '<div class="export-block">' +
      '<h3>' + esc(t('chats.export.time')) + '</h3>' +
      '<div class="export-row" style="flex-wrap:wrap">' +
        '<div class="field" style="flex:1;min-width:130px"><label>' + esc(t('chats.export.from')) + '</label>' +
          '<input class="input mono" type="text" id="exportFrom" inputmode="numeric" maxlength="10" placeholder="YYYY-MM-DD" value="' + dateStr(defFrom) + '"></div>' +
        '<div class="field" style="flex:1;min-width:130px"><label>' + esc(t('chats.export.to')) + '</label>' +
          '<input class="input mono" type="text" id="exportTo" inputmode="numeric" maxlength="10" placeholder="YYYY-MM-DD" value="' + dateStr(new Date()) + '"></div>' +
      '</div>' +
      '<button class="btn" style="margin-top:10px;width:100%" type="button" data-act="exportTime">' + esc(t('chats.export.create')) + '</button>' +
    '</div>' +
    '<div class="export-block"><p class="hint-line" style="margin:0">' + esc(t('chats.export.hint')) + '</p></div>';
}

/* ------------------------------------------------------------------ */
/* 会话文件选择：Telegram Desktop 风格的全屏聊天视图                    */
/* ------------------------------------------------------------------ */
/* 一页固定 100 条；群越活跃服务消息越多，一页里可能一个文件都没有，
   所以翻页必须能在「空页」上继续走，不能把用户卡在加载按钮上。 */
const FILES_PAGE = 100;
/* 一次操作最多连翻几页：链太长时界面只会一直转圈，看着像卡死；
   没翻到内容就接着翻（空页），但每次触发封顶 3 页，剩下的交给用户再点一次。 */
const FILES_MAX_CHAIN = 3;
const FILES_FILTERS = ['all', 'photo', 'video', 'audio', 'document'];

let FilesIO = null;           /* 上滚哨兵的观察器，重绘后要重新挂 */
let FilesScrollAt = 0;        /* 上一次自动翻页的时间，滚动事件别连着打几发 */

function newFilesState(chat) {
  return {
    open: true, chat: chat, items: [], ids: {}, selected: new Set(), next: 0, hasMore: true,
    loading: true, error: '', filter: 'all', busy: false, pages: 0,
    /* counts：appendFileItems 逐条累加，不再每次渲染遍历全部 items */
    counts: { all: 0, photo: 0, video: 0, audio: 0, document: 0 },
    /* nodes：消息 id → 勾选节点，syncFilesSelection 只碰集合里的那几个 */
    nodes: new Map(),
    topDayKey: '', topDayTs: 0,
  };
}

function openChatFiles() {
  const chat = Store.chats.selected;
  if (!chat) return;
  Store.files = newFilesState(chat);
  openModal({
    kind: 'files',
    full: true,
    title: t('files.title'),
    body: '<div class="tg-chat" id="tgChat">' +
        filesTopHTML() + filesFiltersHTML() +
        '<div class="tg-scroll" id="filesBody">' + filesBodyHTML() + '</div>' +
      '</div>',
    foot: filesFootHTML(),
    onClose: () => {
      Store.files.open = false;
      /* 滚动节流的时间戳是模块全局，不清掉的话下次打开会白白等 320ms */
      FilesScrollAt = 0;
      if (FilesIO) { FilesIO.disconnect(); FilesIO = null; }
    },
  });
  bindFilesScroll();
  loadChatFiles(true);
}

/* 列表容器骨架：哨兵 / 状态 / 行区三者分开，翻页时只动行区，不重绘已加载的图片 */
function filesBodyHTML() {
  return '<div id="filesSentinel"></div><div id="filesState"></div><div id="filesRows"></div>';
}

async function loadChatFiles(reset) {
  const F = Store.files;
  if (!F || !F.chat || F.busy) return;
  const box = $('#filesBody');
  const prevH = box ? box.scrollHeight : 0;
  const prevTop = box ? box.scrollTop : 0;
  if (reset) {
    const fresh = newFilesState(F.chat);
    fresh.open = F.open;
    fresh.filter = F.filter;
    Object.assign(F, fresh);
  }
  F.busy = true;
  F.loading = true;
  if (reset) renderFilesList(); else { paintFilesSentinel(); paintFilesState(0); }
  try {
    let guard = 0;
    while (guard < FILES_MAX_CHAIN) {
      guard++;
      F.pages++;
      const qs = 'chat=' + encodeURIComponent(F.chat.id) + '&limit=' + FILES_PAGE +
        (F.next ? '&offset=' + F.next : '');
      const data = await api('/api/messages?' + qs);
      const list = (data && data.messages) || [];
      const prevNext = F.next;
      const added = appendFileItems(F, list);
      F.next = (data && data.next) || 0;
      F.hasMore = !!(data && data.hasMore);
      /* 每翻一页就把新节点插进去、哨兵文案换成「第 N 页…」，
         不等整条链跑完——否则 60 秒的链里界面只有一个不会动的「加载中…」 */
      prependFileNodes(F, added);
      paintFilesSentinel();
      paintFilesState(filesVisible().length);
      renderFilesChips();
      syncFilesSelection();
      /* 空页：这一页没有任何可显示的消息，但 hasMore 还是 true。
         只要还有更早的就接着翻，直到翻出东西 / 到底 / next 不再前进。 */
      if (list.length) break;
      if (!F.hasMore || !F.next || F.next === prevNext) break;
    }
  } catch (e) {
    F.error = (e && e.message) || String(e);
  }
  F.loading = false;
  F.busy = false;
  paintFilesSentinel();
  paintFilesState(filesVisible().length);
  const box2 = $('#filesBody');
  if (box2) {
    /* 首屏贴底（最新消息在下面）；往上翻页时把视野钉在原处，别让内容跳。 */
    box2.scrollTop = reset ? box2.scrollHeight : prevTop + (box2.scrollHeight - prevH);
  }
  bindFilesScroll();
  syncFilesSelection();
}

/* 后端分页的 next 偶尔会重叠（服务消息被跳过时），这里按 id 去重：
   既防重复气泡，也防同一个 id 在页面上出现两次导致勾选错乱。
   返回真正新增的消息，筛选计数同步累加。 */
function appendFileItems(F, list) {
  if (!F.ids) F.ids = {};
  if (!F.counts) F.counts = { all: 0, photo: 0, video: 0, audio: 0, document: 0 };
  const added = [];
  for (let i = 0; i < list.length; i++) {
    const m = list[i];
    if (!m || m.id == null) continue;
    const key = String(m.id);
    if (F.ids[key]) continue;
    F.ids[key] = true;
    F.items.push(m);
    added.push(m);
    F.counts.all++;
    const k = msgKind(m);
    if (k === 'photo' || k === 'video' || k === 'audio') F.counts[k]++;
    else if (k === 'document' || (k === 'other' && m.hasFile)) F.counts.document++;
  }
  return added;
}

/* 把新翻出来（更早）的一页插到行区顶部，不碰已经渲染好的节点。
   chunk 是「旧→新」排好的块；整块插到最前面，所以块尾（这一页最新的一天）
   和已有内容的最早一天（topDayKey）不同时，要补一条分隔。 */
function prependFileNodes(F, added) {
  const rows = $('#filesRows');
  if (!rows || !added || !added.length) return;
  /* API 是新→旧，界面要旧→新；新页比已有的都早，所以整块插到最上面 */
  const vis = added.filter((m) => matchesFilter(m, F.filter)).slice().reverse();
  if (!vis.length) return;
  const chunk = filesChunkHTML(vis);
  let html = chunk.html;
  if (F.topDayKey && F.topDayKey !== chunk.lastKey && F.topDayTs) html += daySepHTML(F.topDayTs);
  const tmp = document.createElement('div');
  tmp.innerHTML = html;
  indexFileNodes(F, tmp);
  while (tmp.firstChild) rows.insertBefore(tmp.firstChild, rows.firstChild);
  F.topDayKey = chunk.firstKey;
  F.topDayTs = chunk.firstTs;
}

function daySepHTML(ts) {
  return '<div class="tg-day"><span>' + esc(dayLabel(ts)) + '</span></div>';
}

/* filesChunkHTML：把一段「旧→新」的消息铺成 HTML，顺便算出首尾日期 */
function filesChunkHTML(list) {
  const parts = [];
  let day = '';
  let firstTs = 0;
  let firstKey = '';
  filesBlocks(list).forEach((b) => {
    const ts = b.album ? b.items[0].date : b.item.date;
    const k = dayKey(ts);
    if (k !== day) {
      day = k;
      if (!firstKey) { firstKey = k; firstTs = ts; }
      parts.push(daySepHTML(ts));
    }
    parts.push(b.album ? albumHTML(b.items) : msgHTML(b.item));
  });
  return { html: parts.join(''), firstKey: firstKey, firstTs: firstTs, lastKey: day };
}

function indexFileNodes(F, root) {
  if (!F.nodes) F.nodes = new Map();
  $$('[data-act="toggleFileMsg"]', root).forEach((el) => {
    const id = parseInt(el.dataset.id, 10);
    if (Number.isFinite(id)) F.nodes.set(id, el);
  });
}

/* 整表重绘（切筛选 / 首次打开 / 重载）。勾选态直接在模板里算好，
   之后 syncFilesSelection 只需要碰变化的那几个 id。 */
function renderFilesList() {
  const box = $('#filesBody');
  if (!box) return;
  const F = Store.files;
  F.nodes = new Map();
  F.topDayKey = '';
  F.topDayTs = 0;
  const rows = $('#filesRows', box);
  const vis = filesVisible();
  if (rows) {
    const chunk = vis.length ? filesChunkHTML(vis) : null;
    rows.innerHTML = chunk ? chunk.html : '';
    if (chunk) { F.topDayKey = chunk.firstKey; F.topDayTs = chunk.firstTs; }
    indexFileNodes(F, rows);
  }
  paintFilesSentinel();
  paintFilesState(vis.length);
  renderFilesChips();
  syncFilesSelection();
}

function paintFilesState(visCount) {
  const el = $('#filesState');
  if (!el) return;
  const F = Store.files;
  let html = '';
  if (F.error) {
    html = '<div class="tg-state is-err">' + esc(t('files.error', { msg: F.error })) +
      '<button class="btn btn-sm" type="button" data-act="filesReload">' + esc(t('common.retry')) + '</button></div>';
  } else if (!F.items.length) {
    html = F.loading
      ? '<div class="tg-state"><span class="spinner"></span>' + esc(t('files.loading')) + '</div>'
      : '<div class="tg-state">' + esc(t('files.empty')) + '</div>';
  } else if (!visCount) {
    /* 筛出来是空的：说明还没翻到这类消息，上面的「加载更早的消息」照样能点 */
    html = '<div class="tg-state">' + esc(t('files.emptyFilter')) + '</div>';
  }
  el.innerHTML = html;
}

/* 勾选态只改 class 和计数：重绘整个列表会让图片重新加载、滚动位置乱跳。
   changed 给定时只碰那几个 id（O(k)）；full=true 时整表对齐一次（清空全部）。 */
function syncFilesSelection(changed, full) {
  const F = Store.files;
  if (!F) return;
  const sel = F.selected;
  const nodes = F.nodes || new Map();
  if (full) {
    nodes.forEach((el, id) => el.classList.toggle('is-on', sel.has(id)));
  } else if (changed && changed.length) {
    for (let i = 0; i < changed.length; i++) {
      const el = nodes.get(changed[i]);
      if (el) el.classList.toggle('is-on', sel.has(changed[i]));
    }
  } else {
    sel.forEach((id) => { const el = nodes.get(id); if (el) el.classList.add('is-on'); });
  }
  const n = sel.size;
  const top = $('#filesSelCount');
  if (top) top.textContent = t('files.selected', { n: n });
  const fc = $('#filesFootCount');
  if (fc) fc.textContent = t('files.selected', { n: n });
  const btn = $('#filesDownloadBtn');
  if (btn) {
    btn.disabled = n === 0;
    btn.textContent = t('files.download', { n: n });
  }
  const clearAll = $('#filesClearAllBtn');
  if (clearAll) clearAll.hidden = F.filter === 'all';
}

/* ------------------------------------------------------------------ */
/* 顶栏 / 筛选条 / 底部操作条                                          */
/* ------------------------------------------------------------------ */
function chatSubLabel(chat) {
  const type = t('chats.type.' + ((chat && chat.type) || 'unknown'));
  const n = num(chat && (chat.participantsCount || chat.members), 0);
  return n > 0 ? type + ' · ' + t('files.members', { n: n }) : type;
}

function filesTopHTML() {
  const F = Store.files;
  const chat = F.chat || {};
  const title = chat.title || String(chat.id || '');
  const ava = chat.id == null ? '' :
    '<img class="tg-ava-img" src="/api/avatar?chat=' + encodeURIComponent(chat.id) + '" alt="" loading="lazy" decoding="async">';
  return '<header class="tg-top">' +
      '<button class="tg-back" type="button" data-act="closeModal" title="' + esc(t('files.back')) + '" aria-label="' + esc(t('files.back')) + '">' + ICON.back + '</button>' +
      '<span class="tg-ava">' + ava + '<span class="tg-ava-ph">' + esc(initialOf(title)) + '</span></span>' +
      '<div class="tg-head-main">' +
        '<div class="tg-name">' + esc(title) + '</div>' +
        '<div class="tg-sub">' + esc(chatSubLabel(chat)) + '</div>' +
      '</div>' +
      '<span class="tg-sel" id="filesSelCount" aria-live="polite">' + esc(t('files.selected', { n: F.selected.size })) + '</span>' +
    '</header>';
}

function filesFiltersHTML() {
  return '<div class="tg-filters" id="filesFilters">' + filesChipsHTML() + '</div>';
}

function renderFilesChips() {
  const filters = $('#filesFilters');
  if (filters) filters.innerHTML = filesChipsHTML();
}

function filesChipsHTML() {
  const F = Store.files;
  const counts = filesFilterCounts();
  return FILES_FILTERS.map((k) => {
    const on = F.filter === k ? ' is-on' : '';
    const n = counts[k] || 0;
    return '<button class="tg-chip' + on + '" type="button" data-act="filesFilter" data-filter="' + k + '">' +
      esc(t('files.filter.' + k)) + (n ? '<i>' + n + '</i>' : '') + '</button>';
  }).join('');
}

/* 计数由 appendFileItems 逐条累加，这里只读快照 */
function filesFilterCounts() {
  const F = Store.files;
  return (F && F.counts) || { all: 0, photo: 0, video: 0, audio: 0, document: 0 };
}

function filesFootHTML() {
  const F = Store.files || { selected: new Set(), filter: 'all' };
  const n = F.selected.size;
  return '<span class="tg-foot-count" id="filesFootCount" aria-live="polite">' + esc(t('files.selected', { n: n })) + '</span>' +
    '<button class="btn btn-sm btn-ghost" type="button" data-act="filesClear">' +
      esc(F.filter === 'all' ? t('files.clear') : t('files.clearFilter', { kind: t('files.filter.' + F.filter) })) + '</button>' +
    /* 筛选下「清空」只清当前类型；想全清要一个明确的入口 */
    '<button class="btn btn-sm btn-ghost" type="button" id="filesClearAllBtn" data-act="filesClearAll"' +
      (F.filter === 'all' ? ' hidden' : '') + '>' + esc(t('files.clearAll')) + '</button>' +
    '<button class="btn btn-sm btn-ghost" type="button" data-act="filesSelectAll" title="' + esc(t('files.selectAllHint')) + '">' +
      esc(t('files.selectAll')) + '</button>' +
    '<span class="spacer"></span>' +
    '<button class="btn" type="button" data-act="closeModal">' + esc(t('common.cancel')) + '</button>' +
    '<button class="btn btn-primary" type="button" id="filesDownloadBtn" data-act="filesDownload"' + (n ? '' : ' disabled') + '>' +
      esc(t('files.download', { n: n })) + '</button>';
}

/* 切换筛选时底栏的「清空全部」要跟着出现/消失 */
function paintFilesFoot() {
  const foot = Modal.el && Modal.el.querySelector('#modalFoot');
  if (foot) foot.innerHTML = filesFootHTML();
  syncFilesSelection();
}

/* 语言切换时只重画弹窗自己（底下的视图不动） */
function repaintFilesModal() {
  const F = Store.files;
  if (!F || !Modal.el || Modal.kind !== 'files') return;
  const body = $('#filesBody');
  const top = body ? body.scrollTop : 0;
  const chat = $('#tgChat');
  if (chat) {
    chat.innerHTML = filesTopHTML() + filesFiltersHTML() +
      '<div class="tg-scroll" id="filesBody">' + filesBodyHTML() + '</div>';
  }
  renderFilesList();
  paintFilesFoot();
  const box = $('#filesBody');
  if (box) box.scrollTop = top;
  bindFilesScroll();
}

/* ------------------------------------------------------------------ */
/* 消息列表                                                            */
/* ------------------------------------------------------------------ */
function msgKind(m) { return (m && m.kind) || 'other'; }

function isGroupChat(chat) { return !!(chat && chat.type === 'group'); }

function matchesFilter(m, f) {
  if (!f || f === 'all') return true;
  const k = msgKind(m);
  if (f === 'document') return k === 'document' || (k === 'other' && !!m.hasFile);
  return k === f;
}

/* API 给的是「新 → 旧」，聊天界面要「旧 → 新」，所以倒着铺 */
function filesVisible() {
  const F = Store.files;
  const out = [];
  for (let i = F.items.length - 1; i >= 0; i--) {
    if (matchesFilter(F.items[i], F.filter)) out.push(F.items[i]);
  }
  return out;
}

/* 相邻且 groupedId 相同的媒体合成一个相册；只在媒体之间合并，文本不参与 */
function isAlbumKind(m) {
  const k = msgKind(m);
  return k === 'photo' || k === 'video' || k === 'document';
}

function filesBlocks(list) {
  const out = [];
  let i = 0;
  while (i < list.length) {
    const m = list[i];
    const gid = num(m.groupedId, 0);
    if (gid > 0 && isAlbumKind(m)) {
      const group = [m];
      let j = i + 1;
      while (j < list.length && num(list[j].groupedId, 0) === gid && isAlbumKind(list[j])) {
        group.push(list[j]);
        j++;
      }
      out.push({ album: true, items: group });
      i = j;
    } else {
      out.push({ album: false, item: m });
      i++;
    }
  }
  return out;
}

/* 「加载更早」永远在列表最上面；即使当前一页没有任何消息也照样给按钮，
   这是 files=1 那种空页还能继续翻的兜底入口。 */
function filesOlderHTML() {
  const F = Store.files;
  if (!F.hasMore) {
    return F.items.length ? '<div class="tg-end">' + esc(t('files.noMore')) + '</div>' : '';
  }
  return '<div class="tg-older" id="filesTopSentinel">' +
      '<button class="btn btn-sm" type="button" data-act="filesLoadMore"' + (F.loading ? ' disabled' : '') + '>' +
      esc(F.loading ? filesProgressLabel() : t('files.loadMore')) + '</button>' +
    '</div>';
}

/* 翻页中给个「第 N 页」的进度，而不是一句不变的「加载中…」 */
function filesProgressLabel() {
  const F = Store.files;
  return t('files.loadingPage', { n: Math.max(1, F.pages || 1) });
}

function paintFilesSentinel() {
  const el = $('#filesSentinel');
  if (el) el.innerHTML = filesOlderHTML();
}

function msgHTML(m) {
  const F = Store.files;
  const out = !!m.out;
  const grouped = isGroupChat(F.chat);
  const on = F.selected.has(m.id);
  const ava = grouped && !out ? senderAvaHTML(m) : '';
  const sender = grouped && !out
    ? '<div class="tg-sender">' + esc(m.senderName || t('common.unknown')) + '</div>' : '';
  return '<div class="tg-row' + (out ? ' is-out' : '') + (grouped ? ' is-group' : '') + '" data-mid="' + esc(m.id) + '">' +
      '<div class="tg-row-ava">' + ava + '</div>' +
      '<div class="tg-row-main">' + sender + msgBodyHTML(m, on) +
        '<div class="tg-time">' + esc(fmtMsgTime(m.date)) + '</div>' +
      '</div>' +
    '</div>';
}

/* 群聊里按发送者 ID 给个稳定色相，头像没加载出来时也是彩色圆圈 */
function avaHue(id) {
  const n = Math.abs(num(id, 0));
  return (n * 47) % 360;
}

function senderAvaHTML(m) {
  const name = m.senderName || t('common.unknown');
  const img = m.senderAvatar
    ? '<img src="' + esc(m.senderAvatar) + '" alt="" loading="lazy" decoding="async">' : '';
  return '<span class="tg-sava" style="--h:' + avaHue(m.senderId) + '" title="' + esc(name) + '">' +
      img + '<span class="tg-sava-ph">' + esc(initialOf(name)) + '</span></span>';
}

function msgBodyHTML(m, on) {
  const k = msgKind(m);
  const isMedia = k === 'photo' || k === 'video';
  /* thumb 缺省当成有：老后端不带这个字段时仍然先试着出图，404 了再退化成图标 */
  if (isMedia && m.thumb !== false) return mediaHTML(m, on);
  if (m.hasFile) return docHTML(m, on);
  return '<div class="tg-text">' + esc(m.text || '') + '</div>';
}

function thumbURL(m) {
  const chat = Store.files && Store.files.chat ? Store.files.chat.id : '';
  return '/api/msgthumb?chat=' + encodeURIComponent(chat) + '&id=' + encodeURIComponent(m.id) + '&w=320';
}

/* 用 width/height 先算好占位尺寸，缩略图回来时不跳版 */
function mediaBox(m) {
  const w = num(m.width, 0);
  const h = num(m.height, 0);
  const MAX_W = 240, MAX_H = 300;
  if (!w || !h) return { w: MAX_W, h: Math.round(MAX_W * 0.75) };
  const s = Math.min(MAX_W / w, MAX_H / h);
  return { w: Math.max(96, Math.round(w * s)), h: Math.max(72, Math.round(h * s)) };
}

function durHTML(m) {
  const d = num(m.duration, 0);
  return (msgKind(m) === 'video' && d > 0) ? '<span class="tg-dur">' + esc(fmtDur(d)) + '</span>' : '';
}

function mediaHTML(m, on) {
  const box = mediaBox(m);
  const size = ' style="width:' + box.w + 'px;height:' + box.h + 'px"';
  const img = '<img src="' + esc(thumbURL(m)) + '" loading="lazy" decoding="async" alt="">';
  const fb = '<span class="tg-media-fb">' + ICON.file + '<i>' + esc(m.file || '') + '</i></span>';
  const tick = '<span class="tg-tick">' + ICON.check + '</span>';
  if (!m.hasFile) {
    return '<div class="tg-media is-static"' + size + '>' + img + fb + durHTML(m) + '</div>';
  }
  return '<button class="tg-media' + (on ? ' is-on' : '') + '" type="button" data-act="toggleFileMsg"' +
      ' data-id="' + esc(m.id) + '"' + size + ' title="' + esc(m.file || m.text || ('#' + m.id)) + '">' +
      img + fb + durHTML(m) + tick + '</button>';
}

/* 相册：1 张单图 / 2 张并排 / 3 张「1 大 2 小」/ 4 张以上 3 列。
   is-2 / is-3 的高度由第一张的真实宽高比决定（CSS: aspect-ratio: var(--album-ar, 3/2)），
   缺宽高时不给这个变量，让 CSS 用 3/2 兜底。
   is-many 超过 9 张时 CSS 只画 9 格并用 ::after 读 data-more 显示「+N」。 */
function albumHTML(items) {
  const n = items.length;
  if (n === 1) return mediaHTML(items[0], Store.files.selected.has(items[0].id));
  const cls = n === 2 ? 'is-2' : n === 3 ? 'is-3' : 'is-many';
  const first = items[0] || {};
  const w = num(first.width, 0);
  const h = num(first.height, 0);
  const ar = (cls !== 'is-many' && w > 0 && h > 0) ? ' style="--album-ar:' + w + ' / ' + h + '"' : '';
  const more = cls === 'is-many' && n > 9 ? ' data-more="+' + (n - 9) + '"' : '';
  return '<div class="tg-album ' + cls + '"' + ar + more + '>' + items.map(albumCellHTML).join('') + '</div>';
}

function albumCellHTML(m) {
  const on = Store.files.selected.has(m.id);
  const inner = '<img src="' + esc(thumbURL(m)) + '" loading="lazy" decoding="async" alt="">' +
    '<span class="tg-media-fb">' + ICON.file + '</span>' + durHTML(m) +
    '<span class="tg-tick">' + ICON.check + '</span>';
  if (!m.hasFile) return '<div class="tg-cell is-static">' + inner + '</div>';
  return '<button class="tg-cell' + (on ? ' is-on' : '') + '" type="button" data-act="toggleFileMsg"' +
    ' data-id="' + esc(m.id) + '" title="' + esc(m.file || ('#' + m.id)) + '">' + inner + '</button>';
}

/* 文件/音频这类没有缩略图的，整行可点：图标 + 文件名 + 大小 */
function docHTML(m, on) {
  const k = msgKind(m);
  const ico = k === 'audio' ? ICON.audio : k === 'video' ? ICON.play : k === 'photo' ? ICON.image : ICON.file;
  const name = m.file || m.text || ('#' + m.id);
  const meta = [t('files.kind.' + k), m.size ? fmtBytes(m.size) : ''].filter(Boolean).join(' · ');
  const inner = '<span class="tg-doc-ico">' + ico + '</span>' +
    '<span class="tg-doc-main"><span class="n">' + esc(name) + '</span><span class="m">' + esc(meta) + '</span></span>' +
    '<span class="tg-tick">' + ICON.check + '</span>';
  if (!m.hasFile) return '<div class="tg-doc is-static">' + inner + '</div>';
  return '<button class="tg-doc' + (on ? ' is-on' : '') + '" type="button" data-act="toggleFileMsg"' +
    ' data-id="' + esc(m.id) + '">' + inner + '</button>';
}

/* ------------------------------------------------------------------ */
/* 上滚自动翻页（按钮仍然保留兜底）                                     */
/* ------------------------------------------------------------------ */
function bindFilesScroll() {
  const box = $('#filesBody');
  if (!box) return;
  if (FilesIO) { FilesIO.disconnect(); FilesIO = null; }
  const sentinel = $('#filesTopSentinel', box);
  if (sentinel && typeof IntersectionObserver === 'function') {
    FilesIO = new IntersectionObserver((ents) => {
      for (let i = 0; i < ents.length; i++) if (ents[i].isIntersecting) maybeLoadOlder();
    }, { root: box, rootMargin: '240px 0px 0px 0px' });
    FilesIO.observe(sentinel);
  }
  if (!box.dataset.bound) {
    box.dataset.bound = '1';
    /* 老浏览器没有 IntersectionObserver 时靠这个兜底。
       先看 hasMore：没有更多可加载时别每个滚动帧都打一次 maybeLoadOlder。 */
    box.addEventListener('scroll', () => {
      const F = Store.files;
      if (!F || !F.open || !F.hasMore) return;
      if (box.scrollTop > 150) return;
      maybeLoadOlder();
    }, { passive: true });
  }
}

function maybeLoadOlder() {
  const F = Store.files;
  if (!F || !F.open || F.busy || F.loading || !F.hasMore) return;
  const now = Date.now();
  if (now - FilesScrollAt < 320) return;   /* 一次滚动别连着打几发 */
  FilesScrollAt = now;
  loadChatFiles(false);
}

/* ------------------------------------------------------------------ */
/* 日期 / 时间                                                         */
/* ------------------------------------------------------------------ */
const DTF = {};
function dtf(opts) {
  const key = locale() + JSON.stringify(opts);
  if (!(key in DTF)) {
    try { DTF[key] = new Intl.DateTimeFormat(locale(), opts); } catch (e) { DTF[key] = null; }
  }
  return DTF[key];
}

function fmtMsgTime(ts) {
  const d = new Date((ts || 0) * 1000);
  if (isNaN(d.getTime())) return '';
  const f = dtf({ hour: '2-digit', minute: '2-digit', hour12: false });
  if (f) { try { return f.format(d); } catch (e) { /* 回退到下面 */ } }
  return String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0');
}

function dayKey(ts) {
  const d = new Date((ts || 0) * 1000);
  return d.getFullYear() + '-' + d.getMonth() + '-' + d.getDate();
}

function dayLabel(ts) {
  const d = new Date((ts || 0) * 1000);
  const now = new Date();
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  const day = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const diff = Math.round((today - day) / 86400000);
  if (diff === 0) return t('files.day.today');
  if (diff === 1) return t('files.day.yesterday');
  const f = dtf({ year: 'numeric', month: 'long', day: 'numeric' });
  if (f) { try { return f.format(d); } catch (e) { /* 回退到下面 */ } }
  return d.getFullYear() + '-' + (d.getMonth() + 1) + '-' + d.getDate();
}

function afterChats() {
  const list = $('#vlist');
  if (list) {
    list.addEventListener('scroll', () => { requestAnimationFrame(renderChatWindow); }, { passive: true });
    renderChatWindow();
  }
  if (!Store.chats.loaded && !Store.chats.loading) loadChats(false);
}

function renderChatWindow() {
  const list = $('#vlist');
  if (!list) return;
  const items = filteredChats();
  const spacer = $('.vlist-spacer', list);
  const rows = $('#vrows', list);
  if (!spacer || !rows) return;
  /* 搜索没命中时要有一个明确的空状态，否则整个面板是空白，只剩「0 个」 */
  const empty = $('#chatNoMatch');
  if (!items.length && Store.chats.loaded) {
    spacer.style.height = '0px';
    rows.style.transform = 'none';
    rows.innerHTML = '<div class="empty" id="chatNoMatch" style="padding:56px 20px">' + ICON.search +
      '<h3>' + esc(t('chats.noMatch')) + '</h3>' +
      '<p>' + esc(t('chats.noMatchHint')) + '</p>' +
      '<button class="btn" type="button" data-act="clearChatSearch">' + esc(t('chats.clearSearch')) + '</button></div>';
    return;
  }
  if (empty) empty.remove();
  spacer.style.height = (items.length * ROW_H) + 'px';
  const h = list.clientHeight || 480;
  const start = Math.max(0, Math.floor(list.scrollTop / ROW_H) - 4);
  const end = Math.min(items.length, Math.ceil((list.scrollTop + h) / ROW_H) + 4);
  rows.style.transform = 'translateY(' + (start * ROW_H) + 'px)';
  rows.innerHTML = items.slice(start, end).map(chatRowHTML).join('');
}

function cachedLabel() {
  return Store.chats.updatedAt ? t('chats.cached', { time: fmtDateTime(Store.chats.updatedAt) }) : '';
}

async function loadChats(force) {
  if (Store.chats.loading) return;
  Store.chats.loading = true;
  Store.chats.error = '';
  if (Store.view === 'chats') {
    const panel = $('.chats-panel');
    if (panel && !Store.chats.loaded) {
      const old = $('#vlist');
      if (old) old.outerHTML = chatsListHTML();
    }
  }
  try {
    const data = await api('/api/chats?limit=500' + (force ? '&refresh=1' : ''));
    Store.chats.list = (data && data.chats) || [];
    Store.chats.cached = !!(data && data.cached);
    Store.chats.updatedAt = (data && data.updatedAt) || '';
    Store.chats.loaded = true;
    if (Store.chats.selected) {
      const found = Store.chats.list.filter((c) => c.id === Store.chats.selected.id)[0];
      if (found) Store.chats.selected = found;
    }
  } catch (e) {
    Store.chats.error = e.message;
    failToast(e);
  } finally {
    Store.chats.loading = false;
    if (Store.view === 'chats') {
      const panel = $('.chats-panel');
      if (panel) {
        const body = panel.querySelector('.chats-loading, .vlist, .empty');
        if (body) body.outerHTML = chatsListHTML();
        const count = $('#chatCount');
        if (count) count.textContent = t('chats.count', { n: filteredChats().length });
        const cch = $('#chatCached');
        if (cch) cch.textContent = cachedLabel();
        afterChats();
      }
    }
  }
}

function selectChat(id) {
  const found = Store.chats.list.filter((c) => String(c.id) === String(id))[0];
  if (!found) return;
  Store.chats.selected = found;
  const side = $('#chatSide');
  if (side) side.innerHTML = chatSideHTML(found);
  $$('.chat-row').forEach((r) => r.classList.toggle('is-active', r.dataset.id === String(id)));
}

/* ------------------------------------------------------------------ */
/* upload view                                                        */
/* ------------------------------------------------------------------ */
/* chat picker modal used by the upload page */
function openChatPicker() {
  openModal({
    kind: 'chats',
    title: t('upload.chat.choose'),
    sub: t('upload.chat.chooseHint'),
    body: '<div class="search-box" style="margin-bottom:10px">' + ICON.search +
      '<input class="input" id="pickSearch" autocomplete="off" placeholder="' + esc(t('upload.chat.placeholder')) + '"></div>' +
      '<div class="pick-list" id="pickList">' + pickListHTML('') + '</div>',
  });
  const input = $('#pickSearch');
  if (input) {
    input.addEventListener('input', () => { const l = $('#pickList'); if (l) l.innerHTML = pickListHTML(input.value); });
    setTimeout(() => input.focus(), 40);
  }
  ensureChats().then(() => { const l = $('#pickList'); if (l) l.innerHTML = pickListHTML(input ? input.value : ''); });
}

function pickListHTML(q) {
  const list = Store.chats.list || [];
  const needle = (q || '').trim().toLowerCase();
  const items = (needle ? list.filter((c) => (c.title + ' ' + (c.username || '') + ' ' + c.id).toLowerCase().indexOf(needle) >= 0) : list).slice(0, 200);
  if (Store.chats.loading && !list.length) {
    return '<div class="mini-empty"><span class="spinner"></span><span>' + esc(t('common.loading')) + '</span></div>';
  }
  if (!items.length) {
    /* 一个会话都没有 vs 搜索没命中，是两件事，不能共用一句话 */
    const none = !needle && !list.length;
    return '<div class="mini-empty">' + ICON.search + '<span>' +
      esc(none ? t('upload.chat.none') : t('upload.chat.empty')) + '</span></div>';
  }
  return items.map((c) =>
    '<button class="pick-item" type="button" data-act="chooseChat" data-id="' + esc(c.id) + '">' +
      chatIco(c.type, c.id) +
      '<span class="pi-main"><span class="pi-title">' + esc(c.title || String(c.id)) + '</span>' +
      '<span class="pi-sub">' + esc((c.username ? '@' + c.username + ' · ' : '') + t('chats.type.' + (c.type || 'unknown'))) + '</span></span>' +
      '<span class="pi-id">' + esc(c.id) + '</span></button>').join('');
}

function viewUpload() {
  const u = Store.upload;
  const chatField = u.chat
    ? '<button class="pick-field has-value" type="button" data-act="openChatPicker">' +
        chatIco(u.chat.type, u.chat.id) +
        '<span class="pf-main"><span class="pf-title">' + esc(u.chat.title || String(u.chat.id)) + '</span>' +
        '<span class="pf-sub">' + esc((u.chat.username ? '@' + u.chat.username + ' · ' : '') + t('chats.type.' + (u.chat.type || 'unknown')) + ' · ' + u.chat.id) + '</span></span>' +
        '<span class="pf-caret">' + ICON.caret + '</span></button>'
    : '<button class="pick-field" type="button" data-act="openChatPicker">' +
        '<span class="chat-ico t-unknown">' + ICON.users + '</span>' +
        '<span class="pf-main"><span class="pf-title muted">' + esc(t('upload.chat.choose')) + '</span>' +
        '<span class="pf-sub">' + esc(t('upload.chat.chooseHint')) + '</span></span>' +
        '<span class="pf-caret">' + ICON.caret + '</span></button>';

  const paths = u.paths.length
    ? '<div class="path-list">' + u.paths.map((p, i) => {
        const th = p.isDir ? '' : fileThumbHTML(p.path, 40);
        return '<div class="path-row' + (th ? ' has-thumb' : '') + '">' +
          (th || '<span class="ico">' + (p.isDir ? ICON.folder : ICON.file) + '</span>') +
          '<span class="p" title="' + esc(p.path) + '">' + esc(p.path) + '</span>' +
          '<span class="sz">' + (p.size ? esc(fmtBytes(p.size)) : (p.isDir ? esc(t('upload.dirTag')) : '')) + '</span>' +
          '<button class="btn btn-sm btn-ghost btn-icon" type="button" data-act="dropPath" data-idx="' + i + '" title="' + esc(t('common.remove')) + '">' + ICON.x + '</button></div>';
      }).join('') + '</div>'
    : '';

  return '<div class="page">' +
    '<section class="card"><div class="card-body">' +
      '<div class="form-grid">' +
        '<div class="field">' +
          '<label>' + esc(t('upload.chat.label')) + '</label>' + chatField +
        '</div>' +
        '<div class="field">' +
          '<label>' + esc(t('upload.paths.label')) + '</label>' +
          '<div class="dropzone' + (u.paths.length ? ' has-items' : '') + '" id="upDrop" data-act="pickUploadFiles" role="button" tabindex="0">' +
            '<span class="dz-ico">' + ICON.up + '</span>' +
            '<span class="dz-main"><span class="dz-title">' + esc(t('upload.drop.title')) + '</span>' +
            '<span class="dz-hint">' + esc(t('upload.drop.hint')) + '</span></span>' +
            '<span class="dz-actions">' +
              '<button class="btn btn-sm" type="button" data-act="pickUploadFiles">' + ICON.file + esc(t('upload.addFiles')) + '</button>' +
              '<button class="btn btn-sm" type="button" data-act="pickUploadDir">' + ICON.folder + esc(t('upload.addDir')) + '</button>' +
            '</span>' +
          '</div>' +
          paths +
        '</div>' +
        '<div class="field"><label>' + esc(t('upload.caption.label')) + '</label>' +
          '<textarea class="textarea plain" style="min-height:66px" data-bind="upload.caption" placeholder="' + esc(t('upload.caption.placeholder')) + '">' + esc(u.caption) + '</textarea></div>' +
        '<div class="adv-checks">' +
          switchHTML('upload.photo', u.photo, t('upload.photo')) +
          switchHTML('upload.remove', u.remove, t('upload.remove')) +
        '</div>' +
        '<div class="form-actions">' +
          '<button class="btn btn-primary" type="button" data-act="startUpload">' + esc(t('upload.start')) + '</button>' +
          '<span class="hint-line" id="uploadHint"></span>' +
        '</div>' +
      '</div>' +
    '</div></section>' +
    '<section class="card">' +
      '<div class="card-head"><h2>' + esc(t('upload.tasks.title')) + '</h2></div>' +
      '<div class="card-body tight" id="uploadTaskArea">' + uploadTaskAreaHTML() + '</div>' +
    '</section>' +
  '</div>';
}

function uploadTaskAreaHTML() {
  const tasks = Store.tasks.filter((x) => x.kind === 'upload');
  if (!tasks.length) return '<div class="mini-empty">' + ICON.up + '<span>' + esc(t('upload.tasks.empty')) + '</span></div>';
  return '<div class="task-list">' + tasks.map(taskCardHTML).join('') + '</div>';
}

async function ensureChats() {
  if (Store.chats.loaded || Store.chats.loading) return;
  try {
    const data = await api('/api/chats?limit=500');
    Store.chats.list = (data && data.chats) || [];
    Store.chats.loaded = true;
    Store.chats.updatedAt = (data && data.updatedAt) || '';
  } catch (e) { failToast(e); }
}

/* ------------------------------------------------------------------ */
/* settings view                                                      */
/* ------------------------------------------------------------------ */
function viewSettings() {
  const s = Store.settings;
  const st = Store.state || {};
  const dirty = !!Store.settingsDirty;
  const langSeg = (['zh-CN', 'en']).map((l) =>
    '<button type="button" data-act="setLang" data-lang="' + l + '" class="' + (Store.lang === l ? 'is-active' : '') + '">' +
    esc(t('lang.label.' + l)) + '</button>').join('');
  const themeSeg = (['dark', 'light']).map((th) =>
    '<button type="button" data-act="setTheme" data-theme="' + th + '" class="' + (Store.theme === th ? 'is-active' : '') + '">' +
    esc(t('settings.theme.' + th)) + '</button>').join('');

  return '<div class="page">' +
    '<section class="card"><div class="card-body">' +
      '<div class="card-head" style="padding:0 0 14px;border:0"><h2>' + esc(t('settings.group.general')) + '</h2></div>' +
      '<div class="settings-grid">' +
        '<div class="field span2"><label>' + esc(t('settings.downloadDir')) + '</label>' +
          '<div class="dir-line"><input class="input" data-bind="settings.downloadDir" value="' + esc(s.downloadDir) + '" spellcheck="false">' +
          '<button class="btn" type="button" data-act="pickSettingsDir">' + ICON.folder + esc(t('common.browse')) + '</button></div>' +
          '<div class="field-hint">' + esc(t('settings.downloadDir.hint')) + '</div></div>' +
        '<div class="field span2"><label>' + esc(t('settings.proxy')) + '</label>' +
          '<input class="input" data-bind="settings.proxy" value="' + esc(s.proxy) + '" placeholder="' + esc(t('settings.proxy.ph')) + '" spellcheck="false">' +
          '<div class="field-hint">' + esc(t('settings.proxy.hint')) + '</div></div>' +
        '<div class="settings-quad span2">' +
          '<div class="field"><label>' + esc(t('settings.threads')) + '</label>' +
            '<input class="input" type="number" min="1" max="64" data-bind="settings.threads" value="' + esc(s.threads) + '">' +
            '<div class="field-hint">' + esc(t('settings.threads.hint')) + '</div></div>' +
          '<div class="field"><label>' + esc(t('settings.limit')) + '</label>' +
            '<input class="input" type="number" min="1" max="64" data-bind="settings.limit" value="' + esc(s.limit) + '">' +
            '<div class="field-hint">' + esc(t('settings.limit.hint')) + '</div></div>' +
          '<div class="field"><label>' + esc(t('settings.poolSize')) + '</label>' +
            '<input class="input" type="number" min="0" max="64" data-bind="settings.poolSize" value="' + esc(s.poolSize) + '">' +
            '<div class="field-hint">' + esc(t('settings.poolSize.hint')) + '</div></div>' +
          '<div class="field"><label>' + esc(t('settings.namespace')) + '</label>' +
            '<input class="input" data-bind="settings.namespace" value="' + esc(s.namespace) + '" spellcheck="false">' +
            '<div class="field-hint">' + esc(t('settings.namespace.hint')) + '</div></div>' +
        '</div>' +
        '<div class="field span2"><label>' + esc(t('settings.template')) + '</label>' +
          '<input class="input mono" data-bind="settings.template" value="' + esc(s.template) + '" spellcheck="false">' +
          '<div class="field-hint">' + esc(t('settings.template.hint')) + '</div></div>' +
      '</div>' +
    '</div></section>' +

    '<section class="card"><div class="card-body">' +
      '<div class="card-head" style="padding:0 0 14px;border:0"><h2>' + esc(t('settings.group.appearance')) + '</h2></div>' +
      '<div class="settings-grid">' +
        '<div class="field"><label>' + esc(t('settings.language')) + '</label>' +
          '<div class="seg" id="langSeg">' + langSeg + '</div>' +
          '<div class="field-hint">' + esc(t('settings.language.hint')) + '</div></div>' +
        '<div class="field"><label>' + esc(t('settings.theme')) + '</label>' +
          '<div class="seg" id="themeSeg">' + themeSeg + '</div></div>' +
      '</div>' +
      '<div class="settings-actions">' +
        '<span class="save-state" id="saveState"></span>' +
        '<span class="hint-line" id="dirtyState"' + (dirty ? '' : ' hidden') + '>' + esc(t('settings.dirty')) + '</span>' +
        '<button class="btn btn-ghost" type="button" id="discardBtn" data-act="discardSettings"' + (dirty ? '' : ' hidden') + '>' +
          esc(t('settings.discard')) + '</button>' +
        '<button class="btn btn-primary" type="button" data-act="saveSettings">' +
          esc(dirty && Store.saveArmed ? t('settings.saveConfirm') : t('settings.save')) + '</button>' +
      '</div>' +
    '</div></section>' +

    '<section class="card"><div class="card-body">' +
      '<div class="card-head" style="padding:0 0 14px;border:0"><h2>' + esc(t('settings.group.about')) + '</h2></div>' +
      '<div class="about-grid">' +
        '<div class="about-item"><span>' + esc(t('settings.about.version')) + '</span><b id="aboutVersion">' + esc(st.version || '—') + '</b></div>' +
        '<div class="about-item"><span>' + esc(t('settings.about.platform')) + '</span><b id="aboutPlatform">' + esc(st.platform || '—') + '</b></div>' +
        '<div class="about-item" style="grid-column:1/-1"><span>' + esc(t('settings.about.dataDir')) + '</span><b id="aboutDataDir">' + esc(st.dataDir || '—') + '</b>' +
          '<div class="hint-line" id="aboutDataDirError"' + (st.dataDirError ? '' : ' hidden') + '>' +
            (st.dataDirError ? esc(t('settings.about.dataDirError', { msg: st.dataDirError })) : '') + '</div></div>' +
        '<div class="about-item" style="grid-column:1/-1"><span>' + esc(t('settings.about.account')) + '</span><b id="aboutAccount">' +
          esc(st.user ? (st.user.username ? '@' + st.user.username : String(st.user.id)) : t('topbar.account.guest')) + '</b></div>' +
        // AGPL-3.0 §13：跑网络服务的一方必须能拿到源码，界面里就要给出这条路。
        // 用 data-act="openURL" 走 /api/open，别用 target="_blank"——WebView2 没有
        // 接 NewWindowRequested，点了会在同一个窗口里把界面顶掉。
        '<div class="about-item"><span>' + esc(t('settings.about.license')) + '</span><b>AGPL-3.0-or-later</b></div>' +
        '<div class="about-item"><span>' + esc(t('settings.about.source')) + '</span>' +
          '<b><a class="about-link" role="button" tabindex="0" data-act="openURL" data-url="' + esc(SOURCE_URL) + '" href="' + esc(SOURCE_URL) + '">' +
          esc(SOURCE_URL.replace(/^https:\/\//, '')) + '</a></b></div>' +
        '<div class="about-item" style="grid-column:1/-1"><span>' + esc(t('settings.about.upstream')) + '</span>' +
          '<b><a class="about-link" role="button" tabindex="0" data-act="openURL" data-url="' + esc(UPSTREAM_URL) + '" href="' + esc(UPSTREAM_URL) + '">' +
          esc(UPSTREAM_URL.replace(/^https:\/\//, '')) + '</a></b></div>' +
      '</div>' +
    '</div></section>' +
  '</div>';
}

function collectSettings() {
  const s = Store.settings;
  return {
    downloadDir: String(s.downloadDir || ''),
    proxy: String(s.proxy || ''),
    threads: parseInt(s.threads, 10),
    limit: parseInt(s.limit, 10),
    poolSize: parseInt(s.poolSize, 10),
    namespace: String(s.namespace || 'default'),
    template: String(s.template || ''),
    language: Store.lang,
    theme: Store.theme,
  };
}

/* validateSettings：先校验再取值。以前是先 clampInt（空串会悄悄变成默认值）
   再校验，所以空输入会被当成合法值存进去。返回第一条出错信息的 key/字段。 */
function validateSettings() {
  const s = Store.settings;
  const fields = [
    { key: 'threads', label: t('settings.threads'), min: 1, max: 64 },
    { key: 'limit', label: t('settings.limit'), min: 1, max: 64 },
    { key: 'poolSize', label: t('settings.poolSize'), min: 0, max: 64 },
  ];
  for (let i = 0; i < fields.length; i++) {
    const f = fields[i];
    const raw = s[f.key];
    const txt = String(raw == null ? '' : raw).trim();
    if (txt === '' || !/^-?\d+$/.test(txt)) {
      return t('settings.invalidNumber', { field: f.label });
    }
    const n = parseInt(txt, 10);
    if (n < f.min || n > f.max) {
      return t('settings.outOfRange', { field: f.label, min: f.min, max: f.max });
    }
  }
  return '';
}

async function saveSettings(btn) {
  const bad = validateSettings();
  if (bad) { toast('error', bad); return; }
  /* 改了 namespace 后端会重启会话（settings.go applyConfig），要先确认 */
  const nextNs = String(Store.settings.namespace || 'default');
  const curNs = (Store.config && Store.config.namespace) || 'default';
  if (nextNs !== curNs && !Store.saveArmed) {
    Store.saveArmed = Date.now();
    renderView();
    return;
  }
  Store.saveArmed = 0;
  const body = collectSettings();
  if (btn) btn.classList.add('is-loading');
  try {
    const cfg = await api('/api/config', { method: 'PUT', body });
    Store.settingsDirty = false;
    if (cfg) applyConfig(cfg);
    if (Store.view === 'settings') renderView();
    const note = $('#saveState');
    if (note) note.textContent = t('settings.saved');
    setTimeout(() => { const n = $('#saveState'); if (n) n.textContent = ''; }, 2600);
    toast('success', t('toast.settingsSaved'));
  } catch (e) { failToast(e); }
  finally { if (btn) btn.classList.remove('is-loading'); }
}

/* discardSettings：丢掉未保存的输入，重新从服务端配置读一遍 */
function discardSettings() {
  Store.settingsDirty = false;
  Store.saveArmed = 0;
  Store.leaveArmed = 0;
  if (Store.config) applyConfig(Store.config);
  if (Store.view === 'settings') renderView();
}

/* applyConfig：设置页有未保存输入时只更新主题/语言/侧栏，不覆盖 Store.settings */
function applyConfig(cfg) {
  if (!cfg) return;
  Store.config = cfg;
  if (!Store.settingsDirty) {
    Store.settings = {
      downloadDir: cfg.downloadDir || '',
      proxy: cfg.proxy || '',
      threads: cfg.threads != null ? cfg.threads : 4,
      limit: cfg.limit != null ? cfg.limit : 2,
      poolSize: cfg.poolSize != null ? cfg.poolSize : 8,
      namespace: cfg.namespace || 'default',
      template: cfg.template || '',
      language: cfg.language || Store.lang,
      theme: cfg.theme || Store.theme,
    };
  }
  if (cfg.theme) applyTheme(cfg.theme, true);
  if (cfg.language && I18N[cfg.language] && cfg.language !== Store.lang) applyLang(cfg.language, true);
  if (!Store.form.dir && cfg.downloadDir) Store.form.dir = cfg.downloadDir;
  const ns = $('#sideNamespace');
  if (ns) ns.textContent = cfg.namespace || 'default';
}

/* 只更新设置页的「关于」区块 + 侧栏：脏状态下 SSE state 到来时走这里，不整页重绘 */
function paintSettingsAbout() {
  const st = Store.state || {};
  const set = (id, v) => { const el = $('#' + id); if (el) el.textContent = v; };
  set('aboutVersion', st.version || '—');
  set('aboutPlatform', st.platform || '—');
  set('aboutDataDir', st.dataDir || '—');
  set('aboutAccount', st.user ? (st.user.username ? '@' + st.user.username : String(st.user.id)) : t('topbar.account.guest'));
  const err = $('#aboutDataDirError');
  if (err) {
    err.textContent = st.dataDirError ? t('settings.about.dataDirError', { msg: st.dataDirError }) : '';
    err.hidden = !st.dataDirError;
  }
}

/* ------------------------------------------------------------------ */
/* doctor view                                                        */
/* ------------------------------------------------------------------ */
function viewDoctor() {
  const checks = Store.checks;
  let summary = '<span class="doctor-summary">' + esc(t('doctor.empty.title')) + '</span>';
  let rows = '<div class="empty" style="padding:36px 20px">' + emptyArt() +
    '<h3>' + esc(t('doctor.empty.title')) + '</h3><p>' + esc(t('doctor.empty.desc')) + '</p></div>';
  if (checks && checks.length) {
    const bad = checks.filter((c) => !c.ok).length;
    summary = '<span class="badge ' + (bad ? 'error' : 'done') + '">' +
      (bad ? esc(t('doctor.fail', { n: bad })) : esc(t('doctor.ok'))) + '</span>';
    rows = '<div class="check-list">' + checks.map((c) =>
      '<div class="check-row ' + (c.ok ? 'ok' : 'bad') + '">' +
        '<span class="check-ico">' + (c.ok ? ICON.check : ICON.alert) + '</span>' +
        '<div><div class="check-name">' + esc(c.name) + '</div>' +
          (c.detail ? '<div class="check-detail">' + esc(c.detail) + '</div>' : '') + '</div>' +
        '<span class="check-ms">' + (c.ms ? esc(t('doctor.ms', { n: c.ms })) : '') + '</span>' +
      '</div>').join('') + '</div>';
  }
  const logs = Store.logs.map(logLineHTML).join('');
  return '<div class="page">' +
    '<section class="card">' +
      '<div class="doctor-head">' +
        '<h2>' + esc(t('doctor.title')) + '</h2>' +
        '<span class="doctor-summary" id="doctorSummary">' + summary + '</span>' +
        '<span class="spacer"></span>' +
        '<button class="btn btn-primary" type="button" data-act="runDoctor" id="doctorBtn">' + esc(t('doctor.run')) + '</button>' +
      '</div>' +
      '<div id="checkArea">' + rows + '</div>' +
    '</section>' +
    '<section class="card log-panel">' +
      '<div class="log-head">' +
        '<div class="left"><h2>' + esc(t('doctor.logs.title')) + '</h2><span class="count" id="logCount">' + esc(t('doctor.logs.count', { n: Store.logs.length })) + '</span></div>' +
        '<div class="left">' +
          '<label class="switch"><input type="checkbox" id="logAuto"' + (Store.logAutoscroll ? ' checked' : '') + '><span class="track"></span>' +
            '<span class="switch-label">' + esc(t('doctor.logs.autoscroll')) + '</span></label>' +
          '<button class="btn btn-sm btn-ghost" type="button" data-act="clearLogs">' + esc(t('doctor.logs.clear')) + '</button>' +
        '</div>' +
      '</div>' +
      '<div class="log-body" id="logBody">' + (logs || '<div class="fs-empty">' + esc(t('doctor.logs.empty')) + '</div>') + '</div>' +
    '</section>' +
  '</div>';
}

function logLineHTML(l) {
  const lvl = (l.level || 'info').toLowerCase();
  return '<div class="log-line ' + esc(lvl) + '"><span class="log-time">' + esc(fmtClock(l.time)) + '</span>' +
    '<span class="log-lvl">' + esc(lvl) + '</span><span class="log-msg">' + esc(l.msg || '') + '</span></div>';
}

function afterDoctor() {
  const body = $('#logBody');
  if (body) body.scrollTop = body.scrollHeight;
  if (!Store.logs.length) loadLogs();
  const auto = $('#logAuto');
  if (auto) auto.addEventListener('change', () => { Store.logAutoscroll = auto.checked; });
}

async function loadLogs() {
  try {
    const data = await api('/api/logs?limit=300');
    Store.logs = ((data && data.lines) || []).slice().sort((a, b) => (Date.parse(a.time) || 0) - (Date.parse(b.time) || 0));
    const body = $('#logBody');
    if (body) {
      body.innerHTML = Store.logs.length ? Store.logs.map(logLineHTML).join('') : '<div class="fs-empty">' + esc(t('doctor.logs.empty')) + '</div>';
      body.scrollTop = body.scrollHeight;
      const c = $('#logCount');
      if (c) c.textContent = t('doctor.logs.count', { n: Store.logs.length });
    }
  } catch (e) { failToast(e); }
}

function appendLog(line) {
  Store.logs.push(line);
  while (Store.logs.length > 300) Store.logs.shift();
  const body = $('#logBody');
  if (!body) return;
  if (Store.logs.length === 1) body.innerHTML = '';
  const tmp = document.createElement('div');
  tmp.innerHTML = logLineHTML(line);
  body.appendChild(tmp.firstChild);
  while (body.children.length > 300) body.removeChild(body.firstChild);
  if (Store.logAutoscroll) body.scrollTop = body.scrollHeight;
  const c = $('#logCount');
  if (c) c.textContent = t('doctor.logs.count', { n: Store.logs.length });
}

async function runDoctor(btn) {
  if (btn) btn.classList.add('is-loading');
  Store.doctorRunning = true;
  try {
    const data = await api('/api/doctor', { method: 'POST' });
    Store.checks = (data && data.checks) || [];
    if (Store.view === 'doctor') renderView();
  } catch (e) { failToast(e); }
  finally { Store.doctorRunning = false; if (btn) btn.classList.remove('is-loading'); }
}

/* ------------------------------------------------------------------ */
/* file system picker                                                 */
/* ------------------------------------------------------------------ */
function openFs(mode, initialPath, onPick) {
  Store.fs = {
    open: true, mode: mode, path: initialPath || '', parent: '', dirs: [], files: [],
    drives: [], selected: [], loading: true, error: '', onPick: onPick,
  };
  openModal({
    kind: 'fs',
    wide: true,
    title: t(mode === 'files' ? 'fs.title.files' : 'fs.title.dir'),
    body: '<div id="fsBody">' + fsBodyHTML() + '</div>',
    foot: fsFootHTML(),
    onClose: () => { Store.fs.open = false; },
  });
  fsLoad(initialPath || '');
}

function fsBodyHTML() {
  const f = Store.fs;
  let items = '';
  if (f.loading) {
    items = '<div class="fs-empty"><span class="spinner" style="display:inline-block;vertical-align:-3px;margin-right:8px"></span>' + esc(t('fs.loading')) + '</div>';
  } else if (f.error) {
    items = '<div class="fs-empty" style="color:var(--err)">' + esc(t('fs.error', { msg: f.error })) + '</div>';
  } else if (!f.dirs.length && !f.files.length && !f.drives.length) {
    items = '<div class="fs-empty">' + esc(t('fs.empty')) + '</div>';
  } else {
    // 盘符只在根目录列出来。每个子目录都顶着一排 C:/D:/E: 会把真正的目录挤下去，
    // 想换盘回根目录（「上一级」）就行。
    if (f.drives.length && !f.path) {
      items += f.drives.map((d) =>
        '<button class="fs-item" type="button" data-act="fsGo" data-path="' + esc(d.path) + '">' +
        '<span class="ico">' + ICON.drive + '</span><span class="name">' + esc(d.name) + '</span></button>').join('');
    }
    if (f.parent !== '' || f.path) {
      items += '<button class="fs-item" type="button" data-act="fsGo" data-path="' + esc(f.parent) + '">' +
        '<span class="ico">' + ICON.up + '</span><span class="name">' + esc(t('fs.up')) + '</span></button>';
    }
    items += f.dirs.map((d) =>
      '<button class="fs-item" type="button" data-act="fsGo" data-path="' + esc(d.path) + '">' +
      '<span class="ico">' + ICON.folder + '</span><span class="name">' + esc(d.name) + '</span></button>').join('');
    items += f.files.map((fl) => {
      const on = f.selected.indexOf(fl.path) >= 0;
      const th = fileThumbHTML(fl.path, 24);
      return '<button class="fs-item' + (on ? ' is-on' : '') + (th ? ' has-thumb' : '') + '" type="button" data-act="fsToggle" data-path="' + esc(fl.path) + '">' +
        (th || ('<span class="ico">' + (on ? ICON.check : ICON.file) + '</span>')) +
        '<span class="name">' + esc(fl.name) + '</span>' +
        '<span class="size">' + esc(fmtBytes(fl.size || 0)) + '</span></button>';
    }).join('');
  }
  return '<div class="fs-path">' + esc(f.path || t('fs.drives')) + '</div>' +
    '<div class="fs-list" id="fsList">' + items + '</div>' +
    (f.mode === 'files' && f.selected.length ? '<div class="hint-line" style="margin-top:8px">' + esc(t('fs.selected', { n: f.selected.length })) + '</div>' : '');
}

function fsFootHTML() {
  const f = Store.fs;
  if (f.mode === 'dir') {
    return '<span class="hint-line" style="flex:1;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">' + esc(f.path || '') + '</span>' +
      '<button class="btn" type="button" data-act="closeModal">' + esc(t('common.cancel')) + '</button>' +
      '<button class="btn btn-primary" type="button" data-act="fsPickDir"' + (f.path ? '' : ' disabled') + '>' + esc(t('fs.pickDir')) + '</button>';
  }
  return '<button class="btn" type="button" data-act="fsAddDir"' + (f.path ? '' : ' disabled') + '>' + esc(t('fs.addDir')) + '</button>' +
    '<span class="spacer"></span>' +
    '<button class="btn" type="button" data-act="closeModal">' + esc(t('common.cancel')) + '</button>' +
    '<button class="btn btn-primary" type="button" data-act="fsAddSelected"' + (f.selected.length ? '' : ' disabled') + '>' +
    esc(t('fs.addSelected', { n: f.selected.length })) + '</button>';
}

function paintFs() {
  const body = $('#modalBody');
  const foot = $('#modalFoot');
  if (body) body.innerHTML = fsBodyHTML();
  if (foot) foot.innerHTML = fsFootHTML();
}

async function fsFetch(f, path) {
  const q = '/api/fs?path=' + encodeURIComponent(path || '') + (f.mode === 'files' ? '&files=1' : '');
  const data = await api(q);
  f.path = (data && data.path) || '';
  f.parent = data && data.parent != null ? data.parent : '';
  f.dirs = (data && data.dirs) || [];
  f.files = (data && data.files) || [];
  f.drives = (data && data.drives) || [];
  f.selected = [];
}

/* 上一级目录；到顶（盘符列表）返回 null，避免死循环 */
function fsParentOf(p) {
  const s = String(p || '');
  if (!s) return null;
  const trimmed = s.replace(/[\\/]+$/, '');
  if (!trimmed) return null;
  const i = Math.max(trimmed.lastIndexOf('\\'), trimmed.lastIndexOf('/'));
  if (i < 0) return null;
  const up = trimmed.slice(0, i);
  if (!up) return null;
  // "F:" 这种裸盘符要再退一级，交给服务端回盘符列表
  return /^[A-Za-z]:$/.test(up) ? '' : up;
}

async function fsLoad(path) {
  const f = Store.fs;
  f.loading = true;
  f.error = '';
  paintFs();
  try {
    await fsFetch(f, path);
  } catch (e) {
    // 初始路径常常已经不存在（用户上次选的目录被删了、换机器了、便携版换盘了）。
    // 别把弹窗停在一行红字上：逐级退到最近的还存在的上级，实在不行退到盘符列表。
    let up = fsParentOf(path);
    let done = false;
    while (up !== null) {
      try {
        await fsFetch(f, up);
        done = true;
        break;
      } catch (_) {
        up = fsParentOf(up);
      }
    }
    if (!done) {
      try {
        await fsFetch(f, '');
      } catch (e2) {
        f.error = (e2 && e2.message) || e.message;
      }
    }
  } finally {
    f.loading = false;
    paintFs();
  }
}

function fsToggle(path) {
  const f = Store.fs;
  const i = f.selected.indexOf(path);
  if (i >= 0) f.selected.splice(i, 1); else f.selected.push(path);
  paintFs();
}

/* ------------------------------------------------------------------ */
/* login modal                                                        */
/* ------------------------------------------------------------------ */
function openLogin() {
  Store.login.open = true;
  if (!Store.login.stage) Store.login.stage = 'connecting';
  openModal({
    kind: 'login',
    title: t('login.title'),
    sub: t('login.subtitle'),
    body: '<div id="loginBody">' + loginBodyHTML() + '</div>',
    onClose: () => { Store.login.open = false; Store.login.stage = ''; },
  });
  paintLogin();
}

function loginBodyHTML() {
  const L = Store.login;
  const stage = L.stage || 'connecting';

  if (stage === 'error') {
    const raw = L.error || '';
    const network = !raw || /timeout|network|connect|refused|proxy|dial|eof|unreachable/i.test(raw);
    return '<div class="login-error"><b>' + esc(t('login.stage.error')) + '</b>' +
      (network ? esc(t('login.error.network')) : esc(t('login.error.generic', { msg: raw }))) + '</div>' +
      '<div class="modal-foot" style="margin:16px -20px -18px;padding:14px 20px">' +
        '<button class="btn" type="button" data-act="closeModal">' + esc(t('common.close')) + '</button>' +
        '<span class="spacer"></span>' +
        '<button class="btn btn-primary" type="button" data-act="loginRetry">' + esc(t('common.retry')) + '</button>' +
      '</div>';
  }

  if (stage === 'need_2fa') {
    return '<form data-act="loginPassword">' +
      '<p class="hint-line" style="margin:0 0 12px">' + esc(t('login.need2faHint')) + '</p>' +
      '<div class="field"><label>' + esc(t('login.password.label')) + '</label>' +
        '<input class="input" type="password" id="loginPass" autocomplete="current-password" placeholder="' + esc(t('login.password.placeholder')) + '"></div>' +
      '<div style="display:flex;gap:10px;justify-content:flex-end;margin-top:16px">' +
        '<button class="btn" type="button" data-act="closeModal">' + esc(t('common.cancel')) + '</button>' +
        '<button class="btn btn-primary" type="submit">' + esc(t('login.submit')) + '</button></div>' +
    '</form>';
  }

  if (stage === 'code_sent' && !L.phoneMode) {
    return '<form data-act="loginCode">' +
      '<p class="hint-line" style="margin:0 0 12px">' + esc(t('login.codeHint')) + '</p>' +
      '<div class="field"><label>' + esc(t('login.code.label')) + '</label>' +
        '<input class="input" id="loginCode" inputmode="numeric" autocomplete="one-time-code" placeholder="' + esc(t('login.code.placeholder')) + '"></div>' +
      '<div style="display:flex;gap:10px;justify-content:flex-end;margin-top:16px">' +
        '<button class="btn" type="button" data-act="closeModal">' + esc(t('common.cancel')) + '</button>' +
        '<button class="btn btn-primary" type="submit">' + esc(t('login.submit')) + '</button></div>' +
    '</form>';
  }

  if (L.phoneMode) {
    return '<form data-act="loginPhone">' +
      '<div class="field"><label>' + esc(t('login.phone.label')) + '</label>' +
        '<input class="input" id="loginPhone" inputmode="tel" autocomplete="tel" placeholder="' + esc(t('login.phone.placeholder')) + '"></div>' +
      '<div style="display:flex;gap:10px;justify-content:flex-end;margin-top:16px">' +
        '<button class="btn" type="button" data-act="loginPhoneBack">' + esc(t('login.phone.back')) + '</button>' +
        '<button class="btn btn-primary" type="submit">' + esc(t('login.phone.send')) + '</button></div>' +
    '</form>';
  }

  if (stage === 'qr' || stage === 'waiting') {
    const qr = L.qrPng
      ? '<div class="qr-frame' + (L.refreshing ? ' is-refreshing' : '') + '"><img src="' + esc(L.qrPng) + '" alt="' + esc(t('login.qr.alt')) + '">' +
        (stage === 'waiting' ? '<span class="qr-scanline"></span>' : '') + '</div>'
      : '<div class="qr-frame"><span class="spinner"></span></div>';
    const state = stage === 'waiting'
      ? '<div class="stage-line"><span class="wave"><i></i><i></i><i></i><i></i><i></i></span><span>' + esc(t('login.stage.waiting')) + '</span></div>'
      : '<div class="stage-line"><span>' + esc(t('login.stage.qr')) + '</span></div>';
    return '<div class="login-qr">' + qr + state +
      '<div class="qr-hint">' + esc(stage === 'waiting' ? t('login.waitingHint') : t('login.qr.hint')) + '</div>' +
      '<div style="display:flex;gap:10px;align-items:center;margin-top:2px">' +
        '<button class="btn btn-primary" type="button" data-act="loginOpenTg">' + ICON.tg + esc(t('login.openTg')) + '</button>' +
        '<button class="btn btn-sm btn-ghost" type="button" data-act="loginPhoneToggle">' + esc(t('login.phone.toggle')) + '</button>' +
      '</div></div>';
  }

  if (stage === 'done') {
    return '<div class="login-qr"><span class="check-ico" style="width:52px;height:52px;background:var(--ok-soft);color:var(--ok)">' + ICON.check + '</span>' +
      '<div class="stage-line">' + esc(t('login.stage.done')) + '</div></div>';
  }

  return '<div class="login-qr"><span class="spinner"></span>' +
    '<div class="stage-line">' + esc(t('login.stage.connecting')) + '</div></div>';
}

function paintLogin() {
  const body = $('#loginBody');
  if (!body) return;
  const sub = Modal.el && Modal.el.querySelector('.modal-head p');
  if (sub) sub.textContent = t('login.sub.' + (Store.login.stage || 'connecting'));
  body.innerHTML = loginBodyHTML();
  if (Store.login.stage === 'need_2fa') {
    const i = $('#loginPass'); if (i) i.focus();
  }
  if (Store.login.stage === 'code_sent') {
    const i = $('#loginCode'); if (i) i.focus();
  }
  if (Store.login.stage === 'qr' || Store.login.stage === 'waiting' || Store.login.stage === 'error') {
    const cta = body.querySelector('.btn-primary');
    if (cta) setTimeout(() => cta.focus(), 20);
  }
}

function onLoginEvent(d) {
  if (!d) return;
  if (d.stage === 'done') {
    Store.login.stage = 'done';
    paintLogin();
    toast('success', t('toast.loginSuccess'));
    setTimeout(() => { closeModal(); loadState(); }, 900);
    return;
  }
  Store.login.stage = d.stage || Store.login.stage;
  if (d.qrPng) Store.login.qrPng = d.qrPng;
  if (d.qrUrl) Store.login.qrUrl = d.qrUrl;
  Store.login.error = d.error || '';
  if (!Modal.el || Modal.kind !== 'login') openLogin();
  paintLogin();
}

/* ------------------------------------------------------------------ */
/* state loading & SSE                                                */
/* ------------------------------------------------------------------ */
function applyState(st) {
  if (!st) return;
  Store.state = st;
  if (st.config) applyConfig(st.config);
  renderBrowserBanner(st);
  renderStateError(st);
  renderChrome();
  /* 设置页有未保存的输入时不能整页重绘（会把输入冲掉），只更新只读的「关于」区块 */
  if (Store.view === 'settings') {
    if (Store.settingsDirty) paintSettingsAbout(); else renderView();
  }
  applyOfflineGates();
}

/* /api/state 的 error 字段：连接 Telegram 失败的原因，常驻横幅（不是一次性 toast） */
function renderStateError(st) {
  const el = document.getElementById('stateBanner');
  if (!el) return;
  const msg = st && st.error ? String(st.error) : '';
  if (!msg) { el.hidden = true; el.innerHTML = ''; return; }
  if (el.dataset.msg === msg) return;
  el.dataset.msg = msg;
  el.hidden = false;
  el.innerHTML = '<span class="banner-text">' + esc(t('state.error', { msg: msg })) + '</span>' +
    '<button class="banner-x" type="button" aria-label="' + esc(t('common.close')) + '" title="' + esc(t('common.close')) + '">×</button>';
  const btn = el.querySelector('.banner-x');
  if (btn) btn.addEventListener('click', () => { el.hidden = true; });
}

/* 离线时把主操作置灰：点了也只会得到一条「请求失败」 */
function applyOfflineGates() {
  const off = Store.conn === 'offline';
  $$('[data-act="startDownload"], [data-act="startUpload"], [data-act="runDoctor"], [data-act="refreshChats"], ' +
     '[data-act="openChatFiles"], [data-act="filesDownload"], [data-act="saveSettings"]').forEach((el) => {
    if (off) { el.dataset.offDisabled = '1'; el.disabled = true; }
    else if (el.dataset.offDisabled === '1') { delete el.dataset.offDisabled; el.disabled = false; }
  });
  const btn = $('#filesDownloadBtn');
  if (btn && !off) {
    const n = Store.files && Store.files.selected ? Store.files.selected.size : 0;
    btn.disabled = n === 0;
  }
}

// 浏览器模式提示：本次没开出独立窗口时，把原因写在页面顶部。
// 只在进程内提示一次（关掉就不再出现），不影响正常使用。
function renderBrowserBanner(st) {
  const el = document.getElementById('browserBanner');
  if (!el) return;
  if (!st || !st.browserMode) { el.hidden = true; return; }
  if (el.dataset.closed === '1') return;
  const reason = st.browserReason || '';
  el.hidden = false;
  const dl = /webview2/i.test(reason)
    ? '<a class="banner-link" href="https://go.microsoft.com/fwlink/p/?LinkId=2124703" target="_blank" rel="noreferrer">' +
      esc(t('browser.download')) + '</a>'
    : '';
  /* 浏览器模式下关标签页不会退出进程，要说清楚，否则用户以为程序已经关了 */
  const tail = '<span class="hint-line" style="flex:1 1 auto;min-width:0">' + esc(t('browser.tabNote')) + '</span>';
  el.innerHTML = '<span class="banner-text">' + esc(t('browser.banner', { reason })) + '</span>' + dl + tail +
    '<button class="banner-x" type="button" aria-label="' + esc(t('common.close')) + '" title="' + esc(t('common.close')) + '">×</button>';
  const btn = el.querySelector('.banner-x');
  if (btn) btn.addEventListener('click', () => { el.dataset.closed = '1'; el.hidden = true; });
}

async function loadState() {
  try {
    const st = await api('/api/state');
    applyState(st);
  } catch (e) {
    failToast(e);
  }
}

async function loadTasks() {
  try {
    const data = await api('/api/tasks');
    const list = (data && data.tasks) || [];
    /* 用户手动移除过的任务不因为重新拉列表而复活（服务端已删的会自然不在列表里） */
    Store.tasks = list.filter((x) => x && !Store.removed.has(x.id));
    Store.tasks.sort((a, b) => String(b.createdAt || '').localeCompare(String(a.createdAt || '')));
    refreshTaskArea();
  } catch (e) { failToast(e); }
}

function upsertTask(task) {
  if (!task || !task.id) return;
  /* 用户刚点过移除的任务，迟到的 SSE 快照不能把它复活 */
  if (Store.removed.has(task.id)) return;
  const i = Store.tasks.findIndex((x) => x.id === task.id);
  if (i >= 0) Store.tasks[i] = task; else Store.tasks.unshift(task);
  Store.tasks.sort((a, b) => String(b.createdAt || '').localeCompare(String(a.createdAt || '')));
  if (Store.view === 'download' || Store.view === 'upload') refreshTaskArea();
}

let es = null;
let retryDelay = 1200;
let retryTimer = null;
let sseConnectedOnce = false;

function connectSSE() {
  if (retryTimer) { clearTimeout(retryTimer); retryTimer = null; }
  if (es) { try { es.close(); } catch (e) { /* ignore */ } es = null; }
  setConn('connecting');
  try { es = new EventSource('/api/events'); } catch (e) { setConn('offline'); scheduleReconnect(); return; }

  es.addEventListener('open', () => {
    retryDelay = 1200;
    setConn('online');
    applyOfflineGates();
    /* 重连成功时服务端只推 state 快照，不推任务列表：
       断线期间的任务变化不补上的话，顶栏写「已连接」而列表是旧的 */
    if (sseConnectedOnce) loadTasks();
    sseConnectedOnce = true;
  });
  es.addEventListener('error', () => {
    if (!es) return;
    if (es.readyState === 2) { setConn('offline'); applyOfflineGates(); scheduleReconnect(); }
    else setConn('reconnecting');
  });
  es.addEventListener('state', (e) => { const d = parseEvent(e); if (d) applyState(d); });
  es.addEventListener('task', (e) => { const d = parseEvent(e); if (d) upsertTask(d); });
  es.addEventListener('login', (e) => { const d = parseEvent(e); if (d) onLoginEvent(d); });
  es.addEventListener('log', (e) => { const d = parseEvent(e); if (d) appendLog(d); });
  es.addEventListener('toast', (e) => { const d = parseEvent(e); if (d) toast(d.kind || 'info', d.msg || ''); });
}

function parseEvent(e) {
  try { return JSON.parse(e.data); } catch (err) { return null; }
}

function scheduleReconnect() {
  if (retryTimer) return;
  retryTimer = setTimeout(() => {
    retryTimer = null;
    retryDelay = Math.min(Math.round(retryDelay * 1.6), 8000);
    connectSSE();
  }, retryDelay);
}

/* ------------------------------------------------------------------ */
/* actions                                                            */
/* ------------------------------------------------------------------ */
/* 接受的链接形式：t.me / telegram.me 的 http(s) 链接，以及 tg://openmessage?… 
   以前只认 t.me/ 子串，telegram.me 和 tg:// 会被静默丢掉，然后提示「请先填写链接」。 */
const TG_URL_RE = /^(?:https?:\/\/)?(?:www\.)?(?:t|telegram)\.me\/[^\s]+$/i;
const TG_SCHEME_RE = /^tg:\/\/openmessage\?[^\s]+$/i;

function isTelegramLink(s) {
  const v = String(s || '').trim();
  return TG_URL_RE.test(v) || TG_SCHEME_RE.test(v);
}

function parseUrls(text) {
  return String(text || '')
    .split(/[\s,;]+/)
    .map((s) => s.trim())
    .filter((s) => s && isTelegramLink(s));
}

function splitList(text) {
  return String(text || '').split(/[,;\s]+/).map((s) => s.trim()).filter(Boolean);
}

const ACTIONS = {
  nav: null,

  toggleAdv(el) {
    Store.form.advOpen = !Store.form.advOpen;
    const grid = $('#advGrid');
    if (grid) grid.hidden = !Store.form.advOpen;
    el.setAttribute('aria-expanded', Store.form.advOpen ? 'true' : 'false');
  },

  toggleTheme() {
    const next = Store.theme === 'dark' ? 'light' : 'dark';
    applyTheme(next, true);
    Store.settings.theme = next;
    renderChrome();
    if (Store.view === 'settings') paintSettingsSegs();
    /* 静默回滚的设置是最糟糕的结果：写失败必须让用户看见 */
    api('/api/config', { method: 'PUT', body: { theme: next } }).catch(failToast);
  },

  setTheme(el) {
    const next = el.dataset.theme;
    if (!next || next === Store.theme) return;   /* 重复点当前段：不写配置、不重绘、不丢焦点 */
    applyTheme(next, true);
    Store.settings.theme = next;
    renderChrome();
    if (Store.view === 'settings') paintSettingsSegs();
    api('/api/config', { method: 'PUT', body: { theme: next } }).catch(failToast);
  },

  setLang(el) {
    const next = el.dataset.lang;
    if (!next || next === Store.lang) return;    /* 同上 */
    applyLang(next, true);
    if (Store.view === 'settings') {
      /* 重绘会把焦点丢到 body 上，按回去原来的那个分段按钮 */
      const btn = $('#langSeg [data-lang="' + next + '"]');
      if (btn) setTimeout(() => btn.focus(), 20);
    }
    api('/api/config', { method: 'PUT', body: { language: next } }).catch(failToast);
  },

  toggleAccountMenu() {
    Store.accountMenu = !Store.accountMenu;
    renderAccountMenu();
  },

  async logout() {
    /* 退出登录会把服务端的 session 删掉，误点一下就得重新扫码，所以做两步确认 */
    const now = Date.now();
    if (!Store.logoutArmed || now - Store.logoutArmed > 4000) {
      Store.logoutArmed = now;
      renderAccount();
      clearTimeout(Store.logoutTimer);
      Store.logoutTimer = setTimeout(() => { Store.logoutArmed = 0; renderAccount(); }, 4000);
      return;
    }
    Store.logoutArmed = 0;
    clearTimeout(Store.logoutTimer);
    Store.accountMenu = false;
    renderAccount();
    try {
      await api('/api/login/logout', { method: 'POST' });
      toast('success', t('toast.logoutDone'));
      loadState();
    } catch (e) { failToast(e); }
  },

  async quitApp() {
    /* 退出程序会停掉服务、终止进程，下载中的任务直接断，也做两步确认 */
    const now = Date.now();
    if (!Store.quitArmed || now - Store.quitArmed > 4000) {
      Store.quitArmed = now;
      renderAccount();
      clearTimeout(Store.quitTimer);
      Store.quitTimer = setTimeout(() => { Store.quitArmed = 0; renderAccount(); }, 4000);
      return;
    }
    Store.quitArmed = 0;
    clearTimeout(Store.quitTimer);
    Store.accountMenu = false;
    renderAccount();
    try {
      await api('/api/quit', { method: 'POST' });
      toast('info', t('toast.quitting'));
    } catch (e) { failToast(e); }
  },

  openLogin() {
    Store.login = { open: true, stage: 'connecting', qrPng: '', qrUrl: '', error: '', phoneMode: false };
    openLogin();
    api('/api/login/qr', { method: 'POST' }).catch((e) => {
      Store.login.stage = 'error';
      Store.login.error = e.message;
      paintLogin();
    });
  },

  closeModal() { closeModal(); },

  pickDir() {
    openFs('dir', Store.form.dir, (path) => {
      Store.form.dir = path;
      const input = $('#dirInput');
      if (input) input.value = path;
    });
  },

  pickSettingsDir() {
    openFs('dir', Store.settings.downloadDir, (path) => {
      Store.settings.downloadDir = path;
      Store.settingsDirty = true;
      const input = $('[data-bind="settings.downloadDir"]');
      if (input) input.value = path;
      paintSettingsDirty();
    });
  },

  addJson() {
    openFs('files', Store.form.dir, (paths) => {
      paths.forEach((p) => { if (Store.form.files.indexOf(p) < 0) Store.form.files.push(p); });
      renderView();
      toast('success', t('toast.fileAdded', { n: paths.length }));
    });
  },

  dropFile(el) {
    const i = parseInt(el.dataset.idx, 10);
    if (Number.isFinite(i)) Store.form.files.splice(i, 1);
    renderView();
  },

  async startDownload(el) {
    const f = Store.form;
    const raw = String(f.urls || '').trim();
    const urls = parseUrls(f.urls);
    if (!urls.length && !f.files.length) {
      /* 区分「什么都没填」和「填了但没一条能认」——后者要说清楚认哪些形式 */
      toast('error', raw ? t('download.needLinkForm') : t('download.needTarget'));
      return;
    }
    if (!String(f.dir || '').trim()) { toast('error', t('download.needDir')); return; }
    el.classList.add('is-loading');
    const body = {
      urls: urls,
      files: f.files,
      dir: f.dir,
      include: splitList(f.include),
      exclude: splitList(f.exclude),
      skipSame: !!f.skipSame,
      rewriteExt: !!f.rewriteExt,
      group: !!f.group,
      desc: !!f.desc,
      takeout: !!f.takeout,
      threads: clampInt(f.threads, 4, 1, 64),
      limit: clampInt(f.limit, 2, 1, 64),
      template: Store.settings.template || '',
    };
    try {
      const res = await api('/api/download', { method: 'POST', body: body });
      el.classList.remove('is-loading');
      /* 记下这次请求体：任务失败时「重试」就是把它原样再 POST 一次 */
      Store.lastDownload.last = body;
      if (res && res.taskId) Store.lastDownload.byId[res.taskId] = body;
      Store.form.urls = '';
      Store.form.files = [];
      toast('success', t('toast.taskCreated'));
      renderView();
      if (res && res.taskId) loadTasks();
    } catch (e) {
      el.classList.remove('is-loading');
      failToast(e);
    }
  },

  async retryTask(el) {
    const id = el.dataset.id;
    const body = Store.lastDownload && Store.lastDownload.byId[id];
    if (!body) { toast('error', t('task.retryUnavailable')); return; }
    el.classList.add('is-loading');
    try {
      const res = await api('/api/download', { method: 'POST', body: body });
      if (res && res.taskId) Store.lastDownload.byId[res.taskId] = body;
      toast('success', t('toast.taskCreated'));
      loadTasks();
    } catch (e) { failToast(e); }
    finally { el.classList.remove('is-loading'); }
  },

  openPath(el) {
    const path = el.dataset.path;
    const mode = el.dataset.mode === 'dir' ? 'dir' : 'file';
    if (!path) return;
    api('/api/open', { method: 'POST', body: { path: path, mode: mode } }).catch(failToast);
  },

  /* 外链统一走这里：交回 Go 侧用系统默认浏览器打开。
     前端自己 window.open 或 target="_blank" 在 WebView2 里要么被吞掉，
     要么把当前界面导航走（NewWindowRequested 没接线）。 */
  openURL(el) {
    const url = el.dataset.url;
    if (!url) return;
    api('/api/open', { method: 'POST', body: { path: url, mode: 'url' } }).catch(failToast);
  },

  copyError(el) {
    copyText(el.dataset.msg || '').then((ok) => {
      toast(ok ? 'success' : 'error', ok ? t('toast.copied') : t('toast.copyFailed'));
    });
  },

  async cancelTask(el) {
    const id = el.dataset.id;
    el.classList.add('is-loading');
    try {
      await api('/api/tasks/' + encodeURIComponent(id) + '/cancel', { method: 'POST' });
      toast('info', t('toast.canceled'));
    } catch (e) { failToast(e); }
    finally { el.classList.remove('is-loading'); }
  },

  async removeTask(el) {
    const id = el.dataset.id;
    const task = Store.tasks.filter((x) => x.id === id)[0];
    const onDisk = !!(task && (task.files || []).some((f) => f && f.status === 'done'));
    const now = Date.now();
    /* 任务已经在磁盘上留下了文件：移除只删记录不删文件，仍然要点两次 */
    if (onDisk && !(Store.removeArmed.id === id && now - Store.removeArmed.at < 4000)) {
      Store.removeArmed = { id: id, at: now };
      refreshTaskArea();
      clearTimeout(Store.removeTimer);
      Store.removeTimer = setTimeout(() => { Store.removeArmed = { id: '', at: 0 }; refreshTaskArea(); }, 4000);
      return;
    }
    Store.removeArmed = { id: '', at: 0 };
    clearTimeout(Store.removeTimer);
    try {
      await api('/api/tasks/' + encodeURIComponent(id) + '/remove', { method: 'POST' });
      Store.removed.add(id);          /* 之后迟到的 SSE task 快照不能把它复活 */
      delete Store.lastDownload.byId[id];
      Store.tasks = Store.tasks.filter((x) => x.id !== id);
      refreshTaskArea();
      toast('info', t('toast.removed'));
    } catch (e) { failToast(e); }
  },

  toggleFiles(el) {
    const id = el.dataset.id;
    const task = Store.tasks.filter((x) => x.id === id)[0];
    const n = task && task.files ? task.files.length : 0;
    if (taskFilesOpen(task, n)) { Store.expanded.delete(id); Store.collapsed.add(id); }
    else { Store.collapsed.delete(id); Store.expanded.add(id); }
    refreshTaskArea();
  },

  async refreshChats(el) {
    el.classList.add('is-loading');
    await loadChats(true);
    el.classList.remove('is-loading');
  },

  selectChat(el) { selectChat(el.dataset.id); },

  openChatFiles() { openChatFiles(); },

  /* 切换筛选只换显示，已勾选的 id 原样留着——用户勾完图片再去看视频不会被清空 */
  filesFilter(el) {
    const F = Store.files;
    if (!F) return;
    const f = el.dataset.filter || 'all';
    if (F.filter === f) return;
    F.filter = f;
    renderFilesList();
    paintFilesFoot();
    const box = $('#filesBody');
    if (box) box.scrollTop = box.scrollHeight;
    bindFilesScroll();
  },

  toggleFileMsg(el) {
    const F = Store.files;
    if (!F) return;
    const id = parseInt(el.dataset.id, 10);
    if (!Number.isFinite(id)) return;
    if (F.selected.has(id)) F.selected.delete(id); else F.selected.add(id);
    syncFilesSelection([id]);   /* 只改这一个节点，不重绘列表 */
  },

  filesSelectAll() {
    const F = Store.files;
    if (!F) return;
    /* 当前筛选下看得见的文件已经全选 → 再点一次就是取消这批（toggle）；
       否则补上缺的。只动当前筛选，别把别的类型悄悄选上或清掉。 */
    const vis = filesVisible().filter((m) => m.hasFile);
    if (!vis.length) return;
    const allOn = vis.every((m) => F.selected.has(m.id));
    const changed = [];
    for (let i = 0; i < vis.length; i++) {
      const id = vis[i].id;
      if (allOn) { if (F.selected.delete(id)) changed.push(id); }
      else if (!F.selected.has(id)) { F.selected.add(id); changed.push(id); }
    }
    syncFilesSelection(changed);
  },

  filesClear() {
    const F = Store.files;
    if (!F) return;
    /* 只清当前筛选下的选择；别的类型不动 */
    const changed = [];
    filesVisible().forEach((m) => { if (F.selected.delete(m.id)) changed.push(m.id); });
    syncFilesSelection(changed);
  },

  filesClearAll() {
    const F = Store.files;
    if (!F) return;
    F.selected.clear();
    syncFilesSelection(null, true);
  },

  filesReload() {
    const F = Store.files;
    if (!F || F.busy) return;
    loadChatFiles(true);
  },

  filesLoadMore() {
    const F = Store.files;
    if (!F || F.busy) return;
    loadChatFiles(false);
  },

  async filesDownload(el) {
    const F = Store.files;
    if (!F || !F.selected.size) return;
    el.classList.add('is-loading');
    const n = F.selected.size;
    const body = {
      dir: (Store.settings && Store.settings.downloadDir) || '',
      chats: [{ chat: String(F.chat.id), ids: Array.from(F.selected) }],
    };
    try {
      const res = await api('/api/download', { method: 'POST', body: body });
      Store.lastDownload.last = body;
      if (res && res.taskId) Store.lastDownload.byId[res.taskId] = body;
      closeModal();
      toast('success', t('files.queued', { n: n }));
      go('download');
      /* 弹窗关掉后焦点被还给开弹窗的按钮；把焦点放到视图上，
         否则读屏用户会被丢回文档开头 */
      const view = $('#view');
      if (view) setTimeout(() => view.focus(), 60);
    } catch (e) { failToast(e); el.classList.remove('is-loading'); }
  },

  async exportLast(el) {
    const chat = Store.chats.selected;
    if (!chat) return;
    const n = clampInt($('#exportLast') ? $('#exportLast').value : 100, 100, 1, 100000);
    el.classList.add('is-loading');
    try {
      await api('/api/chats/export', {
        method: 'POST',
        body: { chat: String(chat.id), type: 'last', input: [n], output: '', filter: 'true', withContent: false, topic: 0 },
      });
      toast('success', t('toast.exportCreated'));
      loadTasks();
    } catch (e) { failToast(e); }
    finally { el.classList.remove('is-loading'); }
  },

  async exportTime(el) {
    const chat = Store.chats.selected;
    if (!chat) return;
    const from = $('#exportFrom') ? $('#exportFrom').value : '';
    const to = $('#exportTo') ? $('#exportTo').value : '';
    if (!from || !to) { toast('error', t('chats.export.needRange')); return; }
    const valid = (v) => /^\d{4}-\d{2}-\d{2}$/.test(v) && !isNaN(new Date(v + 'T00:00:00').getTime());
    if (!valid(from) || !valid(to)) { toast('error', t('chats.export.badDate')); return; }
    const a = Math.floor(new Date(from + 'T00:00:00').getTime() / 1000);
    const b = Math.floor(new Date(to + 'T23:59:59').getTime() / 1000);
    if (a > b) { toast('error', t('chats.export.badRange')); return; }
    el.classList.add('is-loading');
    try {
      await api('/api/chats/export', {
        method: 'POST',
        body: { chat: String(chat.id), type: 'time', input: [a, b], output: '', filter: 'true', withContent: false, topic: 0 },
      });
      toast('success', t('toast.exportCreated'));
      loadTasks();
    } catch (e) { failToast(e); }
    finally { el.classList.remove('is-loading'); }
  },

  chooseChat(el) {
    const id = el.dataset.id;
    const chat = (Store.chats.list || []).filter((c) => String(c.id) === String(id))[0];
    if (!chat) return;
    Store.upload.chat = chat;
    closeModal();
    renderView();
  },

  openChatPicker() { openChatPicker(); },

  pickUploadFiles() {
    openFs('files', '', (paths) => {
      paths.forEach((p) => {
        if (!Store.upload.paths.some((x) => x.path === p)) Store.upload.paths.push({ path: p, isDir: false, size: 0 });
      });
      renderView();
    });
  },

  pickUploadDir() {
    openFs('dir', '', (path) => {
      if (!Store.upload.paths.some((x) => x.path === path)) Store.upload.paths.push({ path: path, isDir: true, size: 0 });
      renderView();
    });
  },

  dropPath(el) {
    const i = parseInt(el.dataset.idx, 10);
    if (Number.isFinite(i)) Store.upload.paths.splice(i, 1);
    renderView();
  },

  async startUpload(el) {
    const u = Store.upload;
    if (!u.chat) { toast('error', t('upload.needChat')); return; }
    if (!u.paths.length) { toast('error', t('upload.needPaths')); return; }
    el.classList.add('is-loading');
    try {
      await api('/api/upload', {
        method: 'POST',
        body: {
          chat: String(u.chat.id), thread: 0, paths: u.paths.map((p) => p.path),
          caption: u.caption || '', photo: !!u.photo, remove: !!u.remove,
        },
      });
      el.classList.remove('is-loading');
      toast('success', t('toast.taskCreated'));
      Store.upload.paths = [];
      Store.upload.caption = '';
      renderView();
      loadTasks();
    } catch (e) {
      el.classList.remove('is-loading');
      failToast(e);
    }
  },

  async saveSettings(el) { await saveSettings(el); },

  discardSettings() { discardSettings(); },

  clearChatSearch() {
    Store.chats.query = '';
    const input = $('#chatSearch');
    if (input) input.value = '';
    const count = $('#chatCount');
    if (count) count.textContent = t('chats.count', { n: filteredChats().length });
    renderChatWindow();
    if (input) input.focus();
  },

  async runDoctor(el) { await runDoctor(el); },

  clearLogs() {
    const n = Store.logs.length;
    if (!n) { toast('info', t('toast.logsAlreadyEmpty')); return; }
    Store.logs = [];
    const body = $('#logBody');
    if (body) body.innerHTML = '<div class="fs-empty">' + esc(t('doctor.logs.empty')) + '</div>';
    const c = $('#logCount');
    if (c) c.textContent = t('doctor.logs.count', { n: 0 });
    /* 告诉用户到底清掉了多少行 */
    toast('info', t('toast.logsCleared', { n: n }));
  },

  loginOpenTg() {
    const url = Store.login.qrUrl;
    if (!url) return;
    api('/api/open', { method: 'POST', body: { path: url, mode: 'url' } }).catch(failToast);
  },

  loginPhoneToggle() {
    Store.login.phoneMode = true;
    paintLogin();
  },

  loginPhoneBack() {
    Store.login.phoneMode = false;
    paintLogin();
  },

  loginRetry() {
    Store.login.stage = 'connecting';
    paintLogin();
    api('/api/login/qr', { method: 'POST' }).catch((e) => {
      Store.login.stage = 'error';
      Store.login.error = e.message;
      paintLogin();
    });
  },

  fsGo(el) { fsLoad(el.dataset.path || ''); },

  fsToggle(el) { fsToggle(el.dataset.path); },

  fsPickDir() {
    const path = Store.fs.path;
    const cb = Store.fs.onPick;
    closeModal();
    if (cb && path) cb(path);
  },

  fsAddSelected() {
    const paths = Store.fs.selected.slice();
    const cb = Store.fs.onPick;
    closeModal();
    if (cb && paths.length) cb(paths);
  },

  fsAddDir() {
    const path = Store.fs.path;
    const cb = Store.fs.onPick;
    closeModal();
    if (cb && path) cb([path]);
  },
};

/* ------------------------------------------------------------------ */
/* global bindings                                                    */
/* ------------------------------------------------------------------ */
function bindGlobal() {
  document.addEventListener('click', (e) => {
    const el = e.target.closest('[data-act]');
    if (el) {
      const fn = ACTIONS[el.dataset.act];
      if (fn) { e.preventDefault(); fn(el, e); return; }
    }
    if (!e.target.closest('.account')) {
      if (Store.accountMenu) { Store.accountMenu = false; renderAccountMenu(); }
    }
    const item = e.target.closest('#nav .nav-item');
    if (item) go(item.dataset.nav);
  });

  /* 缩略图/头像加载失败统一处理。error 事件不冒泡，所以用捕获阶段。
     后端约定：404 = 真的没有头像/缩略图，直接退化成图标或首字母；
     401/5xx = 传输失败，按退避重试；重试用完才标记「加载失败」。 */
  document.addEventListener('error', (e) => {
    const img = e.target;
    if (!img || img.tagName !== 'IMG') return;
    const src = img.dataset.src || img.getAttribute('src') || '';
    const holder = img.parentNode;
    const degrade = () => {
      if (holder && holder.classList) {
        if (holder.classList.contains('tg-media') || holder.classList.contains('tg-cell')) holder.classList.add('is-broken');
        if (holder.classList.contains('tg-ava') || holder.classList.contains('tg-sava')) holder.classList.add('is-broken');
      }
      img.remove();
    };
    if (!isMediaSrc(src)) { degrade(); return; }
    probeMediaStatus(src).then((status) => {
      /* 404：真的没有，不重试也不计入连败 */
      if (status !== 404 && scheduleMediaRetry(img, src)) return;
      if (status !== 404) bumpMediaFail();
      const parent = img.parentNode;
      if (status !== 404 && parent && parent.appendChild) {
        /* 重试用完了还是失败：留一个「加载失败」标记，而不是静默消失 */
        const mark = document.createElement('span');
        mark.className = 'ava-failed';
        mark.title = t('toast.avatarFailed');
        mark.textContent = '!';
        parent.appendChild(mark);
      }
      degrade();
    });
  }, true);

  /* 图片/头像加载成功就把连败计数清回去 */
  document.addEventListener('load', (e) => {
    const img = e.target;
    if (!img || img.tagName !== 'IMG') return;
    const src = img.dataset.src || img.getAttribute('src') || '';
    if (isMediaSrc(src)) resetMediaFail();
  }, true);

  /* 回车/空格触发 role="button" 的文件行 */
  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Enter' && e.key !== ' ') return;
    const el = e.target.closest ? e.target.closest('[role="button"][data-act]') : null;
    if (!el || el.tagName === 'BUTTON') return;
    e.preventDefault();
    const fn = ACTIONS[el.dataset.act];
    if (fn) fn(el, e);
  });

  document.addEventListener('submit', (e) => {
    const form = e.target.closest('form[data-act]');
    if (!form) return;
    e.preventDefault();
    const act = form.dataset.act;
    if (act === 'loginPassword') submitLoginPassword(form);
    else if (act === 'loginCode') submitLoginCode(form);
    else if (act === 'loginPhone') submitLoginPhone(form);
  });

  document.addEventListener('input', (e) => {
    const bind = e.target.dataset ? e.target.dataset.bind : null;
    if (!bind) return;
    const value = e.target.type === 'checkbox' ? e.target.checked : e.target.value;
    setPath(Store, bind, value);
    if (bind.indexOf('settings.') === 0) {
      /* 设置页有未保存的输入：SSE 推来的配置不能覆盖它，applyState 也不能整页重绘 */
      Store.settingsDirty = true;
      Store.saveArmed = 0;
      paintSettingsDirty();
    }
    if (bind === 'chats.query') {
      if ($('#chatCount')) $('#chatCount').textContent = t('chats.count', { n: filteredChats().length });
      renderChatWindow();
    }
  });

  document.addEventListener('change', (e) => {
    const bind = e.target.dataset ? e.target.dataset.bind : null;
    if (!bind) return;
    setPath(Store, bind, e.target.type === 'checkbox' ? e.target.checked : e.target.value);
    if (bind.indexOf('settings.') === 0) {
      Store.settingsDirty = true;
      Store.saveArmed = 0;
      paintSettingsDirty();
    }
  });

  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
      /* 弹窗里有勾选时，第一次 Esc 先清选择，第二次才关弹窗 */
      if (Modal.kind === 'files' && Store.files && Store.files.selected.size) {
        e.preventDefault();
        ACTIONS.filesClearAll();
        return;
      }
      if (Modal.el) { e.preventDefault(); closeModal(); return; }
      if (Store.accountMenu) { Store.accountMenu = false; renderAccountMenu(); }
      return;
    }
    if ((e.ctrlKey || e.metaKey) && !e.altKey && /^[1-5]$/.test(e.key)) {
      e.preventDefault();
      go(VIEWS[parseInt(e.key, 10) - 1]);
      return;
    }
    if (Modal.kind === 'files' && (e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey) {
      const k = (e.key || '').toLowerCase();
      if (k === 'a') { e.preventDefault(); ACTIONS.filesSelectAll(); return; }
      if (k === 'd') { e.preventDefault(); ACTIONS.filesClear(); return; }
    }
    if (Modal.kind === 'files' && !e.ctrlKey && !e.metaKey && !e.altKey &&
        (e.key === 'ArrowDown' || e.key === 'ArrowUp' || e.key === 'Home' || e.key === 'End')) {
      if (rovingFilesFocus(e.key)) e.preventDefault();
    }
  });

  /* 焦点钉在当前行（roving tabindex），方向键在 [data-mid] 行之间移动 */
  document.addEventListener('focusin', (e) => {
    const row = e.target.closest ? e.target.closest('#filesBody [data-mid]') : null;
    if (row) setRovingRow(row);
  });

  $('#themeBtn').addEventListener('click', () => {
    ACTIONS.toggleTheme();
  });

  window.addEventListener('hashchange', route);

  bindDragDrop();
  bindUnload();
}

function bindDragDrop() {
  let depth = 0;
  const veil = $('#dropVeil');
  const show = (on) => { if (veil) veil.classList.toggle('is-active', on); };
  window.addEventListener('dragenter', (e) => {
    if (!e.dataTransfer) return;
    e.preventDefault();
    depth++;
    show(true);
  });
  window.addEventListener('dragover', (e) => { e.preventDefault(); if (e.dataTransfer) e.dataTransfer.dropEffect = 'copy'; });
  window.addEventListener('dragleave', (e) => {
    e.preventDefault();
    depth = Math.max(0, depth - 1);
    if (!depth) show(false);
  });
  /* 拖拽在窗口外被取消（Esc / 松在别处）时不会发 drop，没有 dragend 的话
     depth 永远 > 0，遮罩会一直挂到下一次 drop。 */
  window.addEventListener('dragend', () => {
    depth = 0;
    show(false);
  });
  window.addEventListener('drop', (e) => {
    e.preventDefault();
    depth = 0;
    show(false);
    if (!e.dataTransfer) return;
    const files = Array.prototype.slice.call(e.dataTransfer.files || []);
    const text = e.dataTransfer.getData('text/plain') || '';
    if (files.length) { handleDroppedFiles(files); return; }
    if (text) {
      const links = text.split(/\s+/).filter(isTelegramLink);
      if (links.length) {
        addUrlsToForm(links.join('\n'));
        toast('success', t('toast.fileAdded', { n: links.length }));
      } else {
        toast('error', t('toast.dropUnsupported'));
      }
    }
  });
}

function addUrlsToForm(text) {
  Store.form.urls = (Store.form.urls ? Store.form.urls.replace(/\s*$/, '\n') : '') + text;
  if (Store.view !== 'download') go('download'); else renderView();
}

function handleDroppedFiles(files) {
  let handled = 0;
  files.forEach((file) => {
    if (!/\.json$/i.test(file.name)) return;
    handled++;
    const reader = new FileReader();
    reader.onload = () => {
      const links = extractLinks(String(reader.result || ''));
      if (links.length) {
        addUrlsToForm(links.join('\n'));
        toast('success', t('toast.linksAdded', { n: links.length }));
      } else {
        toast('error', t('toast.jsonNoLinks'));
      }
    };
    reader.onerror = () => toast('error', t('toast.dropUnsupported'));
    reader.readAsText(file);
  });
  if (!handled) toast('error', t('toast.dropUnsupported'));
}

/* extractLinks：从 .json 导出里抽 t.me 链接。
   路径段里允许 %XX 和查询串（?single、?comment=…），否则带参数的链接会被截断。 */
function extractLinks(text) {
  const out = [];
  const seen = {};
  const re = /(?:https?:\/\/)?(?:www\.)?(?:t|telegram)\.me\/[A-Za-z0-9_+\/%.-]*(?:\?[A-Za-z0-9_=&%.-]*)?/g;
  let m;
  while ((m = re.exec(text)) !== null) {
    const link = m[0].replace(/^https?:\/\//, '').replace(/^www\./i, '').replace(/[.,;)]+$/, '');
    if (seen[link]) continue;
    seen[link] = 1;
    out.push(link);
    if (out.length > 2000) break;
  }
  return out;
}

/* 剪贴板：优先 async API，失败则退回 execCommand（WebView2 里通常都可用） */
function copyText(s) {
  const text = String(s == null ? '' : s);
  if (!text) return Promise.resolve(false);
  if (navigator.clipboard && navigator.clipboard.writeText) {
    return navigator.clipboard.writeText(text).then(() => true, () => legacyCopy(text));
  }
  return Promise.resolve(legacyCopy(text));
}

function legacyCopy(text) {
  try {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', 'readonly');
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    ta.remove();
    return !!ok;
  } catch (e) { return false; }
}

/* 设置页：只动脏标记和按钮，不整页重绘（会丢输入焦点） */
function paintSettingsDirty() {
  const dirty = !!Store.settingsDirty;
  const d = $('#dirtyState');
  if (d) d.hidden = !dirty;
  const b = $('#discardBtn');
  if (b) b.hidden = !dirty;
  const save = $('[data-act="saveSettings"]');
  if (save) save.textContent = dirty && Store.saveArmed ? t('settings.saveConfirm') : t('settings.save');
}

/* 设置页：只换主题/语言分段的高亮，不整页重绘 */
function paintSettingsSegs() {
  const seg = $('#themeSeg');
  if (seg) $$('button', seg).forEach((b) => b.classList.toggle('is-active', b.dataset.theme === Store.theme));
  const ls = $('#langSeg');
  if (ls) $$('button', ls).forEach((b) => b.classList.toggle('is-active', b.dataset.lang === Store.lang));
}

/* 文件选择弹窗：roving tabindex 的焦点行 */
let FilesFocusRow = null;

function setRovingRow(row) {
  if (FilesFocusRow && FilesFocusRow !== row) {
    FilesFocusRow.tabIndex = -1;
    FilesFocusRow.classList.remove('is-focus');
  }
  FilesFocusRow = row;
  if (row) { row.tabIndex = 0; row.classList.add('is-focus'); }
}

function rovingFilesFocus(key) {
  const box = $('#filesBody');
  if (!box) return false;
  const rows = $$('[data-mid]', box);
  if (!rows.length) return false;
  let i = rows.indexOf(FilesFocusRow);
  if (i < 0) {
    const cur = document.activeElement && document.activeElement.closest ? document.activeElement.closest('#filesBody [data-mid]') : null;
    i = cur ? rows.indexOf(cur) : -1;
  }
  let next;
  if (key === 'ArrowDown') next = Math.min(rows.length - 1, i + 1);
  else if (key === 'ArrowUp') next = Math.max(0, i - 1);
  else if (key === 'Home') next = 0;
  else next = rows.length - 1;
  if (next === i || next < 0) return false;
  const row = rows[next];
  setRovingRow(row);
  const target = row.querySelector('[data-act="toggleFileMsg"]') || row;
  if (target && target.focus) target.focus();
  if (row.scrollIntoView) row.scrollIntoView({ block: 'nearest' });
  return true;
}

function bindUnload() {
  window.addEventListener('beforeunload', (e) => {
    const running = Store.tasks.some((x) => x.status === 'running' || x.status === 'queued');
    if (running) {
      e.preventDefault();
      e.returnValue = '';
      return '';
    }
    return undefined;
  });
}

/* login form submits ----------------------------------------- */
async function submitLoginPassword(form) {
  const input = $('#loginPass');
  const btn = form.querySelector('button[type="submit"]');
  const password = input ? input.value : '';
  if (!password) return;
  if (btn) btn.classList.add('is-loading');
  try {
    await api('/api/login/qr/password', { method: 'POST', body: { password: password } });
    Store.login.stage = 'waiting';
    paintLogin();
  } catch (e) { failToast(e); }
  finally { if (btn) btn.classList.remove('is-loading'); }
}

async function submitLoginCode(form) {
  const input = $('#loginCode');
  const btn = form.querySelector('button[type="submit"]');
  const code = input ? input.value.trim() : '';
  if (!code) return;
  if (btn) btn.classList.add('is-loading');
  try {
    await api('/api/login/code/verify', { method: 'POST', body: { code: code } });
  } catch (e) { failToast(e); }
  finally { if (btn) btn.classList.remove('is-loading'); }
}

async function submitLoginPhone(form) {
  const input = $('#loginPhone');
  const btn = form.querySelector('button[type="submit"]');
  const phone = input ? input.value.trim() : '';
  if (!phone) return;
  if (btn) btn.classList.add('is-loading');
  try {
    await api('/api/login/code', { method: 'POST', body: { phone: phone } });
    Store.login.stage = 'code_sent';
    paintLogin();
  } catch (e) { failToast(e); }
  finally { if (btn) btn.classList.remove('is-loading'); }
}

/* ------------------------------------------------------------------ */
/* boot                                                               */
/* ------------------------------------------------------------------ */
function loadI18n() {
  return fetch('/i18n.json', { credentials: 'same-origin' }).then((r) => {
    if (!r.ok) throw new Error('i18n ' + r.status);
    return r.json();
  }).then((data) => { I18N = data || {}; });
}

function boot() {
  loadI18n().then(() => {
    Store.lang = (I18N['zh-CN'] ? 'zh-CN' : Object.keys(I18N)[0] || 'en');
    try {
      const savedTheme = localStorage.getItem('tdl.theme');
      if (savedTheme === 'light' || savedTheme === 'dark') applyTheme(savedTheme, false);
      const savedLang = localStorage.getItem('tdl.lang');
      if (savedLang && I18N[savedLang]) Store.lang = savedLang;
    } catch (e) { /* ignore */ }
    document.documentElement.lang = Store.lang;
    applyStaticI18n();
    bindGlobal();
    Store.view = 'download';
    route();
    renderChrome();
    loadState();
    loadTasks();
    connectSSE();
  }).catch((err) => {
    const view = $('#view');
    if (view) view.innerHTML = '<div class="boot">' + esc(err && err.message ? err.message : String(err)) + '</div>';
  });
}

if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', boot);
else boot();
