(function () {
  'use strict';

  var SYMBOL = { running: '●', stopped: '○', problem: '▲', missing: '✕', starting: '…' };
  var HEADERS = { 'Content-Type': 'application/json', 'X-Sftpx': '1' };
  var list = document.getElementById('list');
  var summary = document.getElementById('summary');
  var updated = document.getElementById('updated');
  var live = document.getElementById('live');
  var banner = document.getElementById('banner');
  var empty = document.getElementById('empty');
  var help = document.getElementById('help');
  var helpToggle = document.getElementById('help-toggle');
  var cards = new Map();
  var busy = new Map();
  var logOpen = new Set();
  var projects = [];
  var selected = null;
  var failures = 0;
  var bannerFromRefresh = false;

  function el(tag, cls, text) {
    var node = document.createElement(tag);
    if (cls) node.className = cls;
    if (text !== undefined && text !== null) node.textContent = text;
    return node;
  }

  function say(text) {
    live.textContent = '';
    live.textContent = text;
  }

  function showError(text, fromRefresh) {
    bannerFromRefresh = !!fromRefresh;
    banner.textContent = text;
    banner.hidden = false;
  }

  function clearError() {
    banner.textContent = '';
    banner.hidden = true;
  }

  function request(url, body) {
    var opts = body === undefined
      ? { method: 'GET', cache: 'no-store' }
      : { method: 'POST', headers: HEADERS, body: JSON.stringify(body), cache: 'no-store' };
    return fetch(url, opts).then(function (res) {
      return res.json().catch(function () { return {}; }).then(function (data) {
        return { status: res.status, data: data };
      });
    });
  }

  function refresh() {
    return request('api/projects').then(function (r) {
      failures = 0;
      if (bannerFromRefresh) clearError();
      projects = r.data.projects || [];
      render(r.data.summary || {});
      updated.textContent = 'updated ' + new Date().toTimeString().slice(0, 8);
    }).catch(function () {
      failures++;
      if (failures >= 3) {
        showError('the dashboard process ended; run "sftpx ui" again', true);
        list.querySelectorAll('button').forEach(function (b) { b.disabled = true; });
      }
    });
  }

  function render(counts) {
    var parts = [];
    ['running', 'stopped', 'problem', 'missing', 'starting'].forEach(function (k) {
      if (counts[k]) parts.push(counts[k] + ' ' + k);
    });
    summary.textContent = (counts.total || 0) + (counts.total === 1 ? ' project' : ' projects') +
      (parts.length ? ': ' + parts.join(', ') : '');
    empty.hidden = projects.length !== 0;
    var seen = new Set();
    projects.forEach(function (p) {
      seen.add(p.path);
      var li = cards.get(p.path);
      if (!li) {
        li = buildCard(p.path);
        cards.set(p.path, li);
        list.appendChild(li);
      }
      updateCard(li, p);
    });
    cards.forEach(function (li, path) {
      if (!seen.has(path)) {
        if (selected === path) selected = null;
        li.remove();
        cards.delete(path);
      }
    });
    if (!selected && projects.length) selected = projects[0].path;
    markSelected();
  }

  function logLine(line) {
    var warn = line.indexOf('! ') >= 0 && line.indexOf('! ') < 40;
    return el('span', warn ? 'err' : '', line + '\n');
  }

  function buildCard(path) {
    var li = el('li', 'card');
    li.setAttribute('role', 'listitem');
    li.tabIndex = -1;
    li.dataset.path = path;
    li.setAttribute('aria-selected', 'false');
    var head = el('div', 'head');
    head.appendChild(el('h2', 'name'));
    head.appendChild(el('span', 'badge'));
    li.appendChild(head);
    li.appendChild(el('p', 'facts mode'));
    li.appendChild(el('p', 'facts remote'));
    li.appendChild(el('p', 'facts sync'));
    li.appendChild(el('ul', 'issues'));
    li.appendChild(el('div', 'conflicts'));
    var actions = el('div', 'actions');
    actions.appendChild(el('button', 'act'));
    var logBtn = el('button', 'log-btn', 'Log');
    logBtn.type = 'button';
    logBtn.addEventListener('click', function () { toggleLog(path); });
    actions.appendChild(logBtn);
    var remove = el('button', 'remove', 'Remove from list');
    remove.type = 'button';
    remove.addEventListener('click', function () { act(path, 'remove'); });
    actions.appendChild(remove);
    li.appendChild(actions);
    li.appendChild(el('pre', 'tail'));
    li.addEventListener('click', function () { select(path); });
    return li;
  }

  function updateCard(li, p) {
    li.dataset.state = p.state;
    li.querySelector('.name').textContent = p.name;
    var badge = li.querySelector('.badge');
    badge.className = 'badge s-' + p.state;
    badge.textContent = (SYMBOL[p.state] || '?') + ' ' + p.state + (p.stateNote ? ' (' + p.stateNote + ')' : '');
    var mode = (p.mode || '-') + (p.modeReason ? ' !' : '');
    li.querySelector('.mode').textContent = 'mode ' + mode + (p.modeReason ? ' - ' + p.modeReason : '');
    li.querySelector('.remote').textContent = p.remote || '?';
    li.querySelector('.sync').textContent = 'last sync ' + (p.lastSyncAgo && p.lastSyncAgo !== '-' ? p.lastSyncAgo : 'never');
    var issues = li.querySelector('.issues');
    issues.textContent = '';
    (p.issues || []).forEach(function (text) { issues.appendChild(el('li', '', text)); });
    var conflicts = li.querySelector('.conflicts');
    conflicts.textContent = '';
    (p.conflicts || []).forEach(function (line) {
      conflicts.appendChild(el('p', 'conflict', 'conflict ' + line + ' - see: sftpx diff "' + line + '"'));
    });
    var tail = li.querySelector('.tail');
    if (!logOpen.has(p.path)) {
      tail.textContent = '';
      (p.logTail || []).forEach(function (line) { tail.appendChild(logLine(line)); });
      tail.hidden = (p.logTail || []).length === 0;
    }
    var action = li.querySelector('.act');
    var label = p.state === 'running' || p.state === 'starting' || p.state === 'problem' ? 'Stop' : 'Start';
    if (busy.has(p.path)) {
      label = busy.get(p.path);
    }
    action.textContent = label;
    action.disabled = busy.has(p.path) || p.state === 'missing';
    action.dataset.kind = label === 'Stop' || label === 'Stopping ...' ? 'stop' : 'start';
    action.onclick = function (ev) {
      ev.stopPropagation();
      act(p.path, action.dataset.kind);
    };
    li.querySelector('.remove').hidden = p.state !== 'missing';
  }

  function markSelected() {
    cards.forEach(function (li, path) {
      var on = path === selected;
      li.setAttribute('aria-selected', on ? 'true' : 'false');
      li.tabIndex = on ? 0 : -1;
    });
  }

  function select(path) {
    selected = path;
    markSelected();
    var li = cards.get(path);
    if (li) li.focus();
  }

  function step(delta) {
    if (!projects.length) return;
    var idx = 0;
    projects.forEach(function (p, i) { if (p.path === selected) idx = i; });
    idx = Math.min(projects.length - 1, Math.max(0, idx + delta));
    select(projects[idx].path);
  }

  function act(path, kind) {
    var p = projects.find(function (x) { return x.path === path; });
    var name = p ? p.name : path;
    if (kind === 'remove') {
      return request('api/remove', { path: path }).then(function (r) {
        say(r.data.message || '');
        if (!r.data.ok) showError(r.data.message || 'could not remove ' + name);
        refresh();
      });
    }
    var verb = kind === 'stop' ? 'Stopping ...' : 'Starting ...';
    busy.set(path, verb);
    refresh();
    return request('api/' + kind, { path: path }).then(function (r) {
      busy.delete(path);
      if (r.data.ok) {
        clearError();
        say(r.data.message || '');
      } else {
        say('');
        showError(r.data.message || 'the ' + kind + ' of ' + name + ' failed');
      }
      refresh();
    }).catch(function () {
      busy.delete(path);
      showError('the dashboard process ended; run "sftpx ui" again', true);
      refresh();
    });
  }

  function toggleLog(path) {
    if (logOpen.has(path)) {
      logOpen.delete(path);
      refresh();
      return;
    }
    logOpen.add(path);
    request('api/log?path=' + encodeURIComponent(path) + '&n=200').then(function (r) {
      var li = cards.get(path);
      if (!li || !logOpen.has(path)) return;
      var tail = li.querySelector('.tail');
      tail.textContent = '';
      (r.data.lines || []).forEach(function (line) { tail.appendChild(logLine(line)); });
      tail.hidden = false;
    });
  }

  function isTyping(target) {
    return target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.isContentEditable);
  }

  document.addEventListener('keydown', function (ev) {
    if (ev.ctrlKey || ev.metaKey || ev.altKey || isTyping(ev.target)) return;
    var key = ev.key;
    if (key === 'ArrowDown' || key === 'j') { ev.preventDefault(); step(1); }
    else if (key === 'ArrowUp' || key === 'k') { ev.preventDefault(); step(-1); }
    else if (key === 's' && selected && !busy.has(selected)) { act(selected, cards.has(selected) && cards.get(selected).querySelector('.act').dataset.kind); }
    else if (key === 'l' && selected) { toggleLog(selected); }
    else if (key === 'r') { refresh(); }
    else if (key === '?') { helpToggle.click(); }
  });

  helpToggle.addEventListener('click', function () {
    help.hidden = !help.hidden;
    helpToggle.setAttribute('aria-expanded', help.hidden ? 'false' : 'true');
  });
  document.getElementById('refresh').addEventListener('click', refresh);

  var timer = null;
  function start() {
    if (timer === null) timer = setInterval(refresh, 2000);
  }
  function stop() {
    if (timer !== null) clearInterval(timer);
    timer = null;
  }
  document.addEventListener('visibilitychange', function () {
    if (document.hidden) stop();
    else { refresh(); start(); }
  });
  refresh();
  start();
})();
