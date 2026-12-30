'use strict';

const $ = (id) => document.getElementById(id);
const LINE = 20; // Line height in pixels, the same as --line in app.css.
const PART = 500; // Lines in one request for a large file.

const TABS = { def: 'Definitions', ref: 'References', sym: 'Occurrences' };

// What the tags can do, from /api/info.
let info = { references: true, update: '', noNames: '' };
let current = { path: '', lines: 0, large: false };
let fileRequest = new AbortController();
let search = null;
let observer = null;

async function get(url, params, signal, method = 'GET') {
  const res = await fetch(url + '?' + new URLSearchParams(params), { signal, method });
  const body = await res.json();
  if (!res.ok) throw new Error(body.error || res.statusText);
  return body;
}

function el(tag, props, ...children) {
  const e = Object.assign(document.createElement(tag), props);
  e.append(...children);
  return e;
}

const aborted = (err) => err.name === 'AbortError';

function report(err) {
  if (!aborted(err)) $('status').textContent = err.message;
}

// Addresses

const encodePath = (path) => path.split('/').map(encodeURIComponent).join('/');
const urlOf = (path, line) => '/src/' + encodePath(path) + (line ? '#L' + line : '');

function parseLocation() {
  const path = location.pathname.startsWith('/src/')
    ? decodeURIComponent(location.pathname.slice(5)) : '';
  const m = /^#L(\d+)(?:-L(\d+))?$/.exec(location.hash);
  if (!m) return { path, from: 0, to: 0 };
  const a = Number(m[1]), b = Number(m[2] || m[1]);
  return { path, from: Math.min(a, b), to: Math.max(a, b) };
}

// History. Each entry remembers its scroll position, and the line of the symbol
// that was clicked to leave it, so that Back returns to that place.

history.scrollRestoration = 'manual';
let scrollTimer = 0;

function saveScroll(line = 0) {
  clearTimeout(scrollTimer);
  history.replaceState({ top: $('code').scrollTop, line }, '');
}

$('code').addEventListener('scroll', () => {
  clearTimeout(scrollTimer);
  scrollTimer = setTimeout(() => saveScroll(), 250);
}, { passive: true });

function go(url, line) {
  saveScroll(line);
  history.pushState(null, '', url);
  show();
}

addEventListener('popstate', () => {
  clearTimeout(scrollTimer);
  show();
});

// Source view

async function show() {
  const at = parseLocation();
  const saved = history.state;
  fileRequest.abort();
  fileRequest = new AbortController();
  const { signal } = fileRequest;
  $('status').textContent = '';
  if (at.path !== current.path || !at.path) {
    if (!at.path) {
      setFile({ path: '', lines: 0 });
      note('Select a file on the left, or press / to find a file or symbol.');
      return;
    }
    $('status').textContent = 'Loading…';
    try {
      const file = await get('/api/file', { path: at.path }, signal);
      setFile(file);
    } catch (err) {
      if (aborted(err)) return;
      setFile({ path: '', lines: 0 });
      note(at.path + ': ' + err.message);
      $('status').textContent = '';
      return;
    }
  }
  if (saved) {
    $('code').scrollTop = saved.top;
    // The panel may have opened since then and cover the line.
    if (saved.line && !lineInView(saved.line)) scrollToLine(saved.line);
  } else if (at.from) {
    scrollToLine(at.from);
  } else {
    $('code').scrollTop = 0;
  }
  markLines();
}

function lineInView(n) {
  const pos = (n - 1) * LINE - $('code').scrollTop;
  return pos >= 0 && pos + LINE <= $('code').clientHeight;
}

function scrollToLine(n) {
  $('code').scrollTop = Math.max(0, (n - 1) * LINE - $('code').clientHeight / 3);
}

function note(text) {
  $('code').replaceChildren(el('div', { className: 'note', textContent: text }));
}

function setFile(file) {
  if (observer) observer.disconnect();
  observer = null;
  current = file;
  $('path').textContent = file.path;
  document.title = file.path ? file.path.split('/').pop() + ' - srcnavi' : 'srcnavi';
  $('status').textContent = '';
  showNotice(file);
  if (file.binary) note('This is a binary file.');
  else if (file.large) showLarge(file);
  else if (file.lines) {
    fillLines($('code'), file.html);
  } else if (file.path) note('This file is empty.');
  if (file.path) revealInTree(file.path).catch(report);
}

function showNotice(file) {
  let text = '';
  if (file.path && !file.binary) {
    if (!file.tagged) text = 'Not in the tags: no links';
    else if (file.stale) text = `Changed after the tags were made: ${info.update}`;
    else if (file.noNames && info.noNames) text = info.noNames;
  }
  $('notice').textContent = text;
  $('notice').title = text;
  $('notice').classList.toggle('warn', Boolean(file.stale && file.tagged));
}

// fillLines sets the real height of the last block, which can be shorter than
// the height that app.css assumes for blocks outside the visible area.
function fillLines(box, html) {
  box.innerHTML = html;
  const last = box.lastElementChild;
  if (last) last.style.containIntrinsicHeight = last.childElementCount * LINE + 'px';
}

// A large file starts as empty blocks of the right height. Each block loads
// when it comes near the visible area, and is emptied when it is far away.
function showLarge(file) {
  const loads = new Map();
  observer = new IntersectionObserver((entries) => {
    for (const { target, isIntersecting } of entries) {
      const pending = loads.get(target);
      if (!isIntersecting) {
        if (pending) pending.abort();
        loads.delete(target);
        target.replaceChildren();
      } else if (!pending) {
        const ctl = new AbortController();
        loads.set(target, ctl);
        get('/api/lines', { path: file.path, from: target.dataset.from, count: PART }, ctl.signal)
          .then(({ html }) => {
            if (ctl.signal.aborted) return;
            fillLines(target, html);
            markLines();
          })
          .catch(report);
      }
    }
  }, { root: $('code'), rootMargin: '2000px 0px' });
  const blocks = [];
  for (let from = 1; from <= file.lines; from += PART) {
    const block = el('div', { className: 'part' });
    block.dataset.from = from;
    block.style.height = Math.min(PART, file.lines - from + 1) * LINE + 'px';
    blocks.push(block);
  }
  $('code').replaceChildren(...blocks);
  blocks.forEach((b) => observer.observe(b));
}

function lineElement(n) {
  let block = $('code');
  if (current.large) {
    block = block.children[Math.floor((n - 1) / PART)];
    n = (n - 1) % PART + 1;
  }
  const chunk = block && block.children[Math.floor((n - 1) / 100)];
  return chunk && chunk.children[(n - 1) % 100];
}

function markLines() {
  for (const e of $('code').querySelectorAll('.l.on')) e.classList.remove('on');
  const { from, to } = parseLocation();
  const button = $('blame');
  button.hidden = !from || !current.lines;
  if (button.hidden) return;
  button.textContent = `Blame ${rangeText(from, to)}`;
  for (let n = from; n <= Math.min(to, current.lines); n++) {
    const e = lineElement(n);
    if (e) e.classList.add('on');
  }
}

$('code').addEventListener('click', (ev) => {
  const number = ev.target.closest('i[data-n]');
  if (number) {
    selectLine(Number(number.dataset.n), ev.shiftKey);
    return;
  }
  const link = ev.target.closest('.l a');
  if (!link || (!ev.shiftKey && !getSelection().isCollapsed)) return;
  const line = Number(link.closest('.l').firstElementChild.dataset.n);
  follow(link.textContent, link.className, line, ev.shiftKey);
});

// Shift+click on a symbol must not select text.
$('code').addEventListener('mousedown', (ev) => {
  if (ev.shiftKey && ev.target.closest('.l a, i[data-n]')) ev.preventDefault();
});

function selectLine(n, extend) {
  const { from } = parseLocation();
  let hash = '#L' + n;
  if (extend && from && from !== n) hash = `#L${Math.min(from, n)}-L${Math.max(from, n)}`;
  history.replaceState({ top: $('code').scrollTop }, '', hash);
  markLines();
}

// Symbols

let clickedLine = 0; // Line that the panel belongs to, 0 for the finder.

// follow handles a click on a symbol. The class of the link is d for a
// definition, r for a name defined in the tree, s for one that is not, and u
// when the server did not check.
async function follow(name, type, line, wantRefs) {
  const from = { name, file: current.path, dir: '' };
  clickedLine = line;
  // Without references, the other definitions are all there is to show.
  const list = info.references ? 'ref' : 'def';
  if (type === 's') return openPanel(from, 'sym');
  if (type === 'd' || (wantRefs && type === 'r')) return openPanel(from, list);
  const page = await startSearch(from, 'def');
  if (!page) return;
  const [first] = page.results;
  if (!first) return info.references ? openPanel(from, 'sym') : renderPanel(from, 'def', page);
  const here = page.results.some((r) => r.path === from.file && r.line === line);
  if (wantRefs || here) return openPanel(from, list);
  if (page.results.length === 1) {
    if (!$('panel').hidden) renderPanel(from, 'def', page);
    return go(urlOf(first.path, first.line), line);
  }
  renderPanel(from, 'def', page);
}

// startSearch cancels the search before it, so at most one runs.
async function startSearch(query, kind, cursor = '') {
  if (search) search.abort();
  const ctl = search = new AbortController();
  $('status').textContent = 'Searching…';
  try {
    const page = await get('/api/' + kind, { ...query, cursor }, ctl.signal);
    $('status').textContent = '';
    return page;
  } catch (err) {
    report(err);
    return null;
  }
}

async function openPanel(query, kind) {
  const page = await startSearch(query, kind);
  if (page) renderPanel(query, kind, page);
}

// showPanel opens the panel with a title and returns the empty box for results.
function showPanel(title, file) {
  if ($('panel').hidden) {
    $('panel').hidden = false;
    // The panel must not cover the line that opened it.
    if (clickedLine && file === current.path && !lineInView(clickedLine)) scrollToLine(clickedLine);
  }
  $('name').textContent = title;
  $('name').title = title;
  $('back').hidden = true;
  $('tabs').replaceChildren();
  $('dir').hidden = true;
  $('results').replaceChildren();
  $('results').scrollTop = 0;
  return $('results');
}

function renderPanel(query, kind, page) {
  const box = showPanel(query.name, query.file);
  $('dir').hidden = false;
  $('dir').value = query.dir;
  const kinds = kind === 'sym' ? ['sym'] : info.references ? ['def', 'ref'] : ['def'];
  $('tabs').replaceChildren(...kinds.map((k) => {
    const b = el('button', { textContent: TABS[k], onclick: () => openPanel(query, k) });
    b.setAttribute('role', 'tab');
    b.setAttribute('aria-selected', k === kind);
    return b;
  }));
  $('dir').onkeydown = (ev) => {
    if (ev.key !== 'Enter') return;
    openPanel({ ...query, dir: $('dir').value.trim().replace(/^\.?\/+|\/+$/g, '') }, kind);
  };
  let shown = 0;
  let lastPath = null;
  const word = new RegExp(`(?<![\\p{L}\\p{N}_])${query.name}(?![\\p{L}\\p{N}_])`, 'u');

  const add = (part) => {
    for (const r of part.results) {
      if (r.path !== lastPath) box.append(el('h3', { textContent: r.path }));
      lastPath = r.path;
      const a = el('a', { href: urlOf(r.path, r.line) }, el('span', { textContent: r.line }));
      const m = word.exec(r.text);
      const code = el('code');
      if (m) {
        code.append(r.text.slice(0, m.index), el('mark', { textContent: m[0] }), r.text.slice(m.index + m[0].length));
      } else {
        code.textContent = r.text;
      }
      a.append(code);
      box.append(a);
    }
    shown += part.results.length;
    $('count').textContent = shown + (part.next ? '+' : '');
    if (!shown) box.append(el('p', { textContent: 'No results.' }));
    if (part.next) {
      const more = el('button', { id: 'more', textContent: 'Show more' });
      more.onclick = async () => {
        more.disabled = true;
        const next = await startSearch(query, kind, part.next);
        if (!more.isConnected) return;
        if (!next) {
          more.disabled = false;
          return;
        }
        more.remove();
        add(next);
      };
      box.append(more);
    }
  };
  add(page);
}

// Blame

const rangeText = (from, to) => (from === to ? `L${from}` : `L${from}-L${to}`);

async function blameSelection() {
  const { from, to } = parseLocation();
  if (!from || !current.lines) return;
  clickedLine = from;
  const file = current.path;
  const result = await startSearch({ path: file, from, to: Math.min(to, current.lines) }, 'blame');
  if (result) renderBlame(file, result, null);
}
$('blame').onclick = blameSelection;

// renderBlame lists the commits behind some lines. The file selects the
// repository; previous is a function that returns to the view before this one.
function renderBlame(file, result, previous) {
  const range = result.groups.length ? ' ' + rangeText(result.from, result.to) : '';
  const version = result.commit ? ` at ${result.commit.slice(0, 12)}` : '';
  const box = showPanel(result.path + range + version, file);
  const commits = new Set(result.groups.map((g) => g.commit.id)).size;
  $('count').textContent = commits === 1 ? '1 commit' : `${commits} commits`;
  $('back').hidden = !previous;
  $('back').onclick = previous;
  if (!result.groups.length) {
    box.append(el('p', { textContent: 'These lines were new in that commit. There is nothing before it.' }));
  }
  const again = () => renderBlame(file, result, previous);
  for (const group of result.groups) box.append(blameGroup(file, result, group, again));
}

// commitID shows a short commit ID, as a link when the repository is on GitHub or GitLab.
function commitID(result, commit) {
  const id = el('code', { textContent: commit.id.slice(0, 12), title: commit.id });
  if (!result.web) return id;
  return el('a', {
    href: result.web + commit.id, target: '_blank', rel: 'noopener noreferrer', title: 'Open the web page of this commit',
  }, id);
}

function blameGroup(file, result, { commit, line, text, origin }, again) {
  const head = el('div', { className: 'commit' });
  if (commit.uncommitted) {
    head.append(el('strong', { textContent: 'Not committed yet' }));
  } else {
    head.append(
      commitID(result, commit),
      el('span', { textContent: commit.date }),
      el('span', { textContent: commit.author }),
      el('strong', { textContent: commit.summary, title: commit.summary }),
    );
  }
  const item = el('article', {}, head);
  if (!commit.uncommitted) {
    const toggle = el('button', { textContent: 'Message' });
    toggle.setAttribute('aria-expanded', 'false');
    let body = null;
    toggle.onclick = async () => {
      if (!body) {
        toggle.disabled = true;
        try {
          const { message } = await get('/api/commit', { file, id: commit.id });
          body = el('pre', { textContent: message, hidden: true });
          head.after(body);
        } catch (err) {
          report(err);
          return;
        } finally {
          toggle.disabled = false;
        }
      }
      body.hidden = !body.hidden;
      toggle.setAttribute('aria-expanded', String(!body.hidden));
    };
    head.append(toggle);
    if (LOOKUPS[result.lookup]) head.append(lookupButton(result.lookup, file, commit, head));
  }
  if (origin.parent) {
    head.append(el('button', {
      textContent: 'Blame before this',
      title: 'Follow these lines past this change',
      onclick: async () => {
        const older = await startSearch({ ...origin, file }, 'blame/before');
        if (older) renderBlame(file, older, again);
      },
    }));
  } else if (commit.boundary) {
    head.append(el('span', { textContent: 'Oldest commit in this repository' }));
  }
  text.forEach((code, i) => {
    const row = [el('span', { textContent: line + i }), el('code', { textContent: code })];
    // Lines of an old version have no place in the source view.
    item.append(result.commit
      ? el('div', { className: 'old' }, ...row)
      : el('a', { href: urlOf(file, line + i) }, ...row));
  });
  return item;
}

// LOOKUPS says how to find where a commit was discussed.
const LOOKUPS = {
  pulls: {
    api: 'pulls',
    badge: 'PR',
    label: 'Find PR',
    title: 'Send this commit ID to GitHub to find its pull request',
    rows: ({ pulls }) => pulls.map((p) => ({
      url: p.url, name: p.name, text: p.title, note: `${p.state} ${p.date}` + (p.author ? ` by ${p.author}` : ''),
    })),
    none: ({ repos }) => `No pull request with this commit was found in ${repos.join(', ')}.`,
  },
  mails: {
    api: 'mails',
    badge: 'LKML',
    label: 'Find mail',
    title: 'Search lore.kernel.org for the date, subject and content of this commit',
    rows: ({ mails }) => mails.map((m) => ({
      url: m.url, name: m.sure ? '' : 'Candidate', unsure: !m.sure, text: m.subject, note: `${m.date} ${m.from} (${m.why})`,
    })),
    none: () => 'No mail found on lore.kernel.org.',
  },
};

LOOKUPS.merges = {
  ...LOOKUPS.pulls,
  badge: 'MR',
  label: 'Find MR',
  title: 'Send this commit ID to GitLab to find its merge request',
  none: ({ repos }) => `No merge request with this commit was found in ${repos.join(', ')}, or in the project it was forked from, if any.`,
};

// lookupButton asks another site, through the server, about a commit.
function lookupButton(kind, file, commit, head) {
  const { api, badge, label, title, rows, none } = LOOKUPS[kind];
  const button = el('button', { textContent: label, title });
  button.onclick = async () => {
    button.disabled = true;
    button.textContent = 'Searching…';
    try {
      const found = await get('/api/' + api, { file, id: commit.id }, undefined, 'POST');
      const box = el('div', { className: 'found' });
      for (const { url, name, text, note, unsure } of rows(found)) {
        if (!url.startsWith('https://')) continue;
        box.append(el('a', { className: unsure ? 'unsure' : '', href: url, target: '_blank', rel: 'noopener noreferrer' },
          el('b', { textContent: badge }), ' ', ...(name ? [el('strong', { textContent: name }), ' '] : []), `${text} `, el('span', { textContent: note })));
      }
      if (!box.children.length) box.append(el('p', { textContent: none(found) }));
      head.after(box);
      button.remove();
      box.scrollIntoView({ block: 'nearest' });
    } catch (err) {
      report(err);
      button.disabled = false;
      button.textContent = label;
    }
  };
  return button;
}

const plainClick = (ev) => ev.button === 0 && !ev.ctrlKey && !ev.metaKey && !ev.shiftKey && !ev.altKey;

document.addEventListener('click', (ev) => {
  const a = ev.target.closest('a[href]');
  if (!a || a.target || !plainClick(ev)) return;
  ev.preventDefault();
  go(a.getAttribute('href'));
});

function closePanel() {
  if (search) search.abort();
  $('status').textContent = '';
  $('panel').hidden = true;
}
$('close').onclick = closePanel;
addEventListener('keydown', (ev) => {
  if (ev.key === 'Escape' && !$('panel').hidden) closePanel();
});

$('grip').addEventListener('pointerdown', (ev) => {
  $('grip').setPointerCapture(ev.pointerId);
  $('grip').onpointermove = (e) => {
    const height = Math.min(Math.max(innerHeight - e.clientY, 80), innerHeight - 120);
    $('panel').style.height = height + 'px';
  };
  $('grip').onlostpointercapture = () => { $('grip').onpointermove = null; };
});

// Finder. One box suggests files and symbols while typing.

const FIND_DELAY = 120; // Milliseconds without typing before a request.
let findTimer = 0;
let findRequest = new AbortController();
let findDone = Promise.resolve();

$('query').addEventListener('input', () => {
  clearTimeout(findTimer);
  findRequest.abort();
  findDone = new Promise((resolve) => {
    findTimer = setTimeout(() => suggest($('query').value.trim()).then(resolve), FIND_DELAY);
  });
});

async function suggest(text) {
  findRequest.abort();
  findRequest = new AbortController();
  const { signal } = findRequest;
  if (!text) return closeHits();
  const isName = /^[\p{L}_][\p{L}\p{N}_]*$/u.test(text);
  try {
    const [names, files] = await Promise.all([
      isName ? get('/api/complete', { prefix: text }, signal) : [],
      get('/api/files', { q: text }, signal),
    ]);
    if (!signal.aborted) renderHits(names, files);
  } catch (err) {
    report(err);
  }
}

function renderHits(names, files) {
  const option = (kind, text, choose) => {
    const e = el('div', { className: 'hit', id: 'hit' + count++, title: text, textContent: text, onclick: choose });
    e.setAttribute('role', 'option');
    e.dataset.kind = kind;
    return e;
  };
  let count = 0;
  const rows = [];
  if (names.length) rows.push(el('h3', { textContent: 'Symbols' }));
  for (const name of names) {
    rows.push(option('symbol', name, () => { leaveFinder(); follow(name, 'r', 0, false); }));
  }
  if (files.length) rows.push(el('h3', { textContent: 'Files' }));
  for (const file of files) {
    rows.push(option('file', file, () => { leaveFinder(); go(urlOf(file)); }));
  }
  if (!count) rows.push(el('p', { textContent: 'No matches.' }));
  $('hits').replaceChildren(...rows);
  $('hits').hidden = false;
  $('hits').scrollTop = 0;
  $('query').setAttribute('aria-expanded', 'true');
  selectHit(0);
}

const hits = () => [...$('hits').querySelectorAll('.hit')];

function selectHit(n) {
  const all = hits();
  for (const e of all) e.removeAttribute('aria-selected');
  $('query').removeAttribute('aria-activedescendant');
  if (!all.length) return;
  const e = all[(n + all.length) % all.length];
  e.setAttribute('aria-selected', 'true');
  $('query').setAttribute('aria-activedescendant', e.id);
  e.scrollIntoView({ block: 'nearest' });
}

function closeHits() {
  $('hits').hidden = true;
  $('hits').replaceChildren();
  $('query').setAttribute('aria-expanded', 'false');
  $('query').removeAttribute('aria-activedescendant');
}

function leaveFinder() {
  clearTimeout(findTimer);
  findRequest.abort();
  closeHits();
  $('query').value = '';
  $('code').focus({ preventScroll: true });
}

$('query').addEventListener('keydown', async (ev) => {
  if (ev.isComposing) return;
  const at = hits().findIndex((e) => e.hasAttribute('aria-selected'));
  if (ev.key === 'ArrowDown') selectHit(at + 1);
  else if (ev.key === 'ArrowUp') selectHit(at - 1);
  else if (ev.key === 'Escape') leaveFinder();
  else if (ev.key === 'Enter') {
    // The list can be older than the text, so wait for the last request.
    const text = $('query').value;
    await findDone;
    if ($('query').value !== text) return;
    const chosen = $('hits').querySelector('[aria-selected]');
    if (chosen) chosen.click();
    return;
  } else return;
  ev.preventDefault();
  ev.stopPropagation();
});

$('query').addEventListener('focus', () => {
  if ($('query').value.trim() && $('hits').hidden) suggest($('query').value.trim());
});
document.addEventListener('pointerdown', (ev) => {
  if (!ev.target.closest('#find')) closeHits();
});

addEventListener('keydown', (ev) => {
  if (ev.key !== 'b' || ev.ctrlKey || ev.metaKey || ev.altKey || ev.target.closest('input')) return;
  blameSelection();
});

addEventListener('keydown', (ev) => {
  if (ev.key !== '/' || ev.ctrlKey || ev.metaKey || ev.altKey || ev.target.closest('input')) return;
  ev.preventDefault();
  $('query').focus();
  $('query').select();
});

// Theme. Without a choice, the page follows the system.

const THEMES = ['auto', 'light', 'dark'];

function setTheme(theme) {
  if (theme === 'auto') {
    delete document.documentElement.dataset.theme;
    localStorage.removeItem('theme');
  } else {
    document.documentElement.dataset.theme = theme;
    localStorage.setItem('theme', theme);
  }
  $('theme').textContent = 'Theme: ' + theme;
}
$('theme').onclick = () => {
  const now = document.documentElement.dataset.theme || 'auto';
  setTheme(THEMES[(THEMES.indexOf(now) + 1) % THEMES.length]);
};
setTheme(document.documentElement.dataset.theme || 'auto');

// File tree. Each directory loads when it is opened for the first time.

async function fillDir(list, dir) {
  const entries = await get('/api/tree', { dir });
  list.replaceChildren(...entries.map((entry) => {
    const path = dir ? dir + '/' + entry.name : entry.name;
    const item = el('li');
    if (entry.dir) {
      const button = el('button', { textContent: entry.name });
      button.setAttribute('aria-expanded', 'false');
      button.onclick = () => toggleDir(button).catch(report);
      button.dataset.path = path;
      item.append(button);
    } else {
      const a = el('a', { href: urlOf(path), textContent: entry.name });
      a.dataset.path = path;
      item.append(a);
    }
    return item;
  }));
}

async function toggleDir(button, open = button.getAttribute('aria-expanded') !== 'true') {
  button.setAttribute('aria-expanded', open);
  let list = button.nextElementSibling;
  if (list) {
    list.hidden = !open;
  } else if (open) {
    list = el('ul');
    button.after(list);
    list.ready = fillDir(list, button.dataset.path).catch((err) => {
      list.remove();
      button.setAttribute('aria-expanded', 'false');
      throw err;
    });
  }
  if (list) await list.ready;
}

const treeItem = (path) => $('tree').querySelector(`[data-path="${CSS.escape(path)}"]`);

async function revealInTree(path) {
  await treeReady;
  const parts = path.split('/');
  for (let i = 1; i < parts.length; i++) {
    const button = treeItem(parts.slice(0, i).join('/'));
    if (!button || current.path !== path) return;
    await toggleDir(button, true);
  }
  if (current.path !== path) return;
  for (const e of $('tree').querySelectorAll('[aria-current]')) e.removeAttribute('aria-current');
  const item = treeItem(path);
  if (!item) return;
  item.setAttribute('aria-current', 'true');
  item.scrollIntoView({ block: 'nearest' });
}

const rootList = el('ul');
$('tree').append(rootList);
const treeReady = fillDir(rootList, '');
treeReady.catch(report);
get('/api/info', {}).then((answer) => {
  info = answer;
  $('home').textContent = info.name;
  $('home').title = info.root;
}).catch(report).finally(show);
