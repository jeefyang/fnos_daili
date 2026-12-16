(function () {
  'use strict';

  var token = (document.querySelector('meta[name="csrf-token"]') || {}).content || '';
  var state = {
    tab: 'list',
    step: 1,
    editId: null,
    originalAppname: '',
    appnameTouched: false,
    mode: 'reverse',
    volumesLoaded: false,
    polling: null,
    lastPackage: null,
    lastOpAppName: '',
    lastOpPort: 0,
    editPort: 0,
    editVolume: '',
    editHasIcon: false,
    iconData: '',
    iconRemove: false,
    iconFetched: false,
    iconLibrary: false,
    iconNasPath: '',
    iconURL: '',
    importPlan: null,
    listTab: 'managed',
    sortKey: 'created',
    sortReverse: false,
    selected: {},
    busy: {},
    settings: { appname_prefix: 'proxy.', appname_suffix: '' },
    network: { known: false, lan: null, client_ip: '', local_ips: [] }
  };

  function $(id) { return document.getElementById(id); }
  function esc(s) {
    return String(s == null ? '' : s).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }
  function msgOf(err) {
    if (!err) return '未知错误';
    return err.message || String(err);
  }

  function apiURL(path) {
    var m = location.pathname.match(/^(.*\/index\.cgi)(?:\/.*)?$/);
    return m ? m[1] + path : path;
  }

  function api(path, opts) {
    opts = opts || {};
    var headers = { 'Accept': 'application/json' };
    if (opts.body !== undefined) headers['Content-Type'] = 'application/json';
    if (opts.method && opts.method !== 'GET') headers['X-CSRF-Token'] = token;
    var init = { method: opts.method || 'GET', headers: headers, credentials: 'same-origin' };
    if (opts.body !== undefined) init.body = JSON.stringify(opts.body);
    return fetch(apiURL(path), init).then(function (res) {
      return res.text().then(function (text) {
        var data = null;
        try { data = text ? JSON.parse(text) : null; } catch (e) { data = null; }
        if (!res.ok) {
          var m = data && data.error ? data.error.message : (text || ('HTTP ' + res.status));
          var err = new Error(m);
          err.code = data && data.error ? data.error.code : 'http_' + res.status;
          throw err;
        }
        return data;
      });
    });
  }

  function waitOperation(opId, every) {
    var interval = every || 900;
    return new Promise(function (resolve, reject) {
      var started = Date.now();
      var tick = function () {
        api('/api/operations/' + encodeURIComponent(opId)).then(function (op) {
          if (op.status === 'running') {
            if (Date.now() - started > 10 * 60 * 1000) {
              reject(new Error('操作超时，请到列表查看状态'));
              return;
            }
            setTimeout(tick, interval);
            return;
          }
          resolve(op);
        }).catch(reject);
      };
      tick();
    });
  }

  function loadSettings() {
    return api('/api/settings').then(function (s) {
      if (s && typeof s.appname_prefix === 'string') {
        state.settings.appname_prefix = s.appname_prefix;
        state.settings.appname_suffix = s.appname_suffix || '';
      }
    }).catch(function () {});
  }

  function loadNetwork() {
    return api('/api/network').then(function (n) {
      state.network = n || { known: false, lan: null, local_ips: [] };
      if (!state.network.local_ips) state.network.local_ips = [];
      if (window.__lastList) renderList(window.__lastList);
      renderNetBanner();
      renderTargetLocalNote();
    }).catch(function () {});
  }

  function renderNetBanner() {
    var b = $('netBanner');
    if (!b) return;
    if (fnConnectHost()) {
      b.style.display = '';
      b.textContent = '当前通过飞牛 FN Connect 访问：入口使用应用子域（https://<appname>-main.<当前域名>/）。若打不开，请先在 FN Connect 里发布该应用。';
    } else if (state.network && state.network.lan === false) {
      b.style.display = '';
      b.textContent = '当前看起来是通过外网访问。列表里的入口使用飞牛所在局域网的独立端口，通常没有映射到公网，直接打开可能打不开。';
    } else {
      b.style.display = 'none';
      b.textContent = '';
    }
  }

  function copyText(text) {
    var done = function () { toast('已复制入口地址'); };
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(done, function () { fallbackCopy(text, done); });
    } else {
      fallbackCopy(text, done);
    }
  }

  function fallbackCopy(text, done) {
    var ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    try { document.execCommand('copy'); done(); } catch (e) { window.prompt('复制入口地址', text); }
    ta.remove();
  }

  function openEntry(url) {
    if (!url) return;
    if (!fnConnectHost() && state.network && state.network.lan === false) {
      openModal('外网访问提示',
        '<div class="alert warn">当前看起来是通过外网访问。这个入口是飞牛所在局域网的独立端口，通常没有映射到公网，直接打开多半不可达。</div>' +
        '<div class="field" style="margin-top:12px"><label>入口地址</label><div class="mono" style="word-break:break-all">' + esc(url) + '</div></div>',
        [
          { label: '复制地址', onClick: function () { copyText(url); } },
          { label: '仍然尝试', cls: 'primary', onClick: function (close) { close(); window.open(url, '_blank', 'noopener'); } }
        ]);
      return;
    }
    window.open(url, '_blank', 'noopener');
  }

  function toast(text, isErr) {
    var wrap = $('toastWrap');
    var div = document.createElement('div');
    div.className = 'toast' + (isErr ? ' err' : '');
    div.textContent = text;
    wrap.appendChild(div);
    setTimeout(function () { div.remove(); }, 4200);
  }

  function statusInfo(s) {
    var map = {
      draft: ['草稿', 'neutral'],
      building: ['生成中', 'info'],
      installing: ['安装中', 'info'],
      starting: ['启动中', 'warn'],
      running: ['运行中', 'ok'],
      installed_not_running: ['已安装未运行', 'warn'],
      uninstalling: ['卸载中', 'warn'],
      failed: ['失败', 'bad'],
      broken: ['异常', 'bad'],
      missing: ['已丢失', 'bad'],
      uninstall_failed: ['卸载失败', 'bad'],
      unmanaged: ['未纳管', 'neutral']
    };
    var v = map[s] || [s || '未知', 'neutral'];
    return { text: v[0], cls: v[1] };
  }

  // FN Connect serves every app entry under its own subdomain:
  // https://<fnDomain>.<current host>/<path>. fnDomain is the entry key with
  // dots replaced by hyphens; the default "Application" suffix is dropped.
  // Our generated entries are always "<appname>.main", so the subdomain is
  // "<appname dots->hyphens>-main". See docs/research/fnos-fnconnect-entry-url.md.
  var FN_CONNECT_SUFFIXES = ['.fnos.net', '.5ddd.com', '.trzznas.com'];

  function fnConnectHost() {
    var host = String(location.hostname || '').toLowerCase();
    for (var i = 0; i < FN_CONNECT_SUFFIXES.length; i++) {
      var s = FN_CONNECT_SUFFIXES[i];
      if (host.length > s.length && host.slice(-s.length) === s) return host;
    }
    return '';
  }

  function fnEntryHost(appname) {
    if (!appname) return '';
    return String(appname).toLowerCase().replace(/\./g, '-') + '-main';
  }

  function entryURL(appname, port, path) {
    var p = path || '', query = '';
    var q = p.indexOf('?');
    if (q >= 0) { query = p.slice(q); p = p.slice(0, q); }
    var suffix = (p ? p + '/' : '/') + query;
    var fnHost = fnConnectHost();
    if (fnHost) return appname ? 'https://' + fnEntryHost(appname) + '.' + fnHost + suffix : '';
    if (!port) return '';
    var host = location.hostname || 'localhost';
    if (host.indexOf(':') >= 0 && host.charAt(0) !== '[') host = '[' + host + ']';
    return 'http://' + host + ':' + port + suffix;
  }

  function fmtTime(s) {
    if (!s) return '';
    var d = new Date(s);
    if (isNaN(d.getTime())) return s;
    var p = function (n) { return String(n).padStart(2, '0'); };
    return (d.getMonth() + 1) + '-' + p(d.getDate()) + ' ' + p(d.getHours()) + ':' + p(d.getMinutes());
  }

  function loadHealth() {
    api('/api/health').then(function (h) {
      var pill = $('cliPill'), text = $('cliText');
      if (h.cli_ok) {
        pill.className = 'pill ok';
        text.textContent = 'appcenter-cli 就绪';
      } else if (h.cli_path) {
        pill.className = 'pill warn';
        text.textContent = 'CLI 存在但无法调用';
      } else {
        pill.className = 'pill bad';
        text.textContent = '未找到 appcenter-cli';
      }
      pill.title = h.cli_path || '需要 root 运行托管台';
    }).catch(function (e) {
      $('cliPill').className = 'pill bad';
      $('cliText').textContent = '环境检查失败';
    });
  }

  function loadList() {
    return api('/api/targets').then(function (data) {
      window.__lastList = data;
      renderList(data);
    }).catch(function (e) {
      $('listBody').innerHTML = '<div class="empty"><div class="big">加载失败</div><div>' + esc(msgOf(e)) + '</div></div>';
    });
  }

  function targetIconURL(sp) {
    if (sp && sp.has_icon) return apiURL('/api/targets/' + encodeURIComponent(sp.id) + '/icon');
    return defaultIconURL();
  }

  function imgFallback() {
    return "this.onerror=null;this.src='" + defaultIconURL() + "'";
  }

  function selectedIDs() {
    return Object.keys(state.selected).filter(function (k) { return state.selected[k]; });
  }

  function pruneSelection(targets) {
    var live = {};
    targets.forEach(function (t) { live[t.spec.id] = true; });
    Object.keys(state.selected).forEach(function (id) {
      if (!live[id]) delete state.selected[id];
    });
  }

  function renderSelectionBar() {
    var bar = $('selectionBar');
    if (!bar) return;
    var ids = selectedIDs();
    if (!ids.length) {
      bar.style.display = 'none';
      bar.innerHTML = '';
      return;
    }
    bar.style.display = '';
    var q = ids.map(encodeURIComponent).join(',');
    bar.innerHTML = '<span class="sel-info">已选 <b>' + ids.length + '</b> 项</span>' +
      '<div class="sel-actions">' +
      '<a class="btn sm" id="selDownload" href="' + esc(apiURL('/api/packages?ids=' + q)) + '">下载所选</a>' +
      '<a class="btn sm" id="selExport" href="' + esc(apiURL('/api/export?ids=' + q)) + '">导出所选</a>' +
      '<button class="btn sm danger" id="selDelete" type="button">删除所选</button>' +
      '<button class="btn sm ghost" id="selClear" type="button">取消选择</button>' +
      '</div>';
  }

  function sortTime(s) {
    var t = Date.parse(s || '');
    return isNaN(t) ? 0 : t;
  }

  function sortCompare(a, b) {
    var av = a.spec || {}, bv = b.spec || {};
    var ar = a.runtime || {}, br = b.runtime || {};
    if (state.sortKey === 'name') {
      return String(av.display_name || '').localeCompare(String(bv.display_name || ''), 'zh') ||
        String(av.appname || '').localeCompare(String(bv.appname || ''));
    }
    if (state.sortKey === 'updated') {
      return sortTime(br.updated_at) - sortTime(ar.updated_at);
    }
    return sortTime(br.created_at) - sortTime(ar.created_at);
  }

  function sortTargets(list) {
    var arr = list.slice();
    arr.sort(function (a, b) {
      var c = sortCompare(a, b);
      if (c !== 0) return state.sortReverse ? -c : c;
      return String((a.spec || {}).appname || '').localeCompare(String((b.spec || {}).appname || ''));
    });
    return arr;
  }

  function renderSortBar() {
    var btns = document.querySelectorAll('#sortGroup [data-sort]');
    for (var i = 0; i < btns.length; i++) {
      var on = btns[i].getAttribute('data-sort') === state.sortKey;
      btns[i].classList.toggle('active', on);
      btns[i].setAttribute('aria-pressed', on ? 'true' : 'false');
    }
    var rev = $('sortReverse');
    if (rev) {
      rev.classList.toggle('active', state.sortReverse);
      rev.setAttribute('aria-pressed', state.sortReverse ? 'true' : 'false');
    }
  }

  function setSort(key, reverse) {
    if (key !== 'name' && key !== 'created' && key !== 'updated') return;
    state.sortKey = key;
    state.sortReverse = !!reverse;
    try {
      localStorage.setItem('daili.sort', JSON.stringify({ key: state.sortKey, reverse: state.sortReverse }));
    } catch (e) {}
    renderSortBar();
    if (window.__lastList) renderList(window.__lastList);
  }

  function renderList(data) {
    closeActionMenu();
    window.__lastList = data;
    var targets = data.targets || [];
    window.__lastTargets = targets;
    var shown = sortTargets(targets);
    var un = data.unmanaged || [];
    if ($('managedCount')) $('managedCount').textContent = targets.length;
    if ($('unmanagedCount')) $('unmanagedCount').textContent = un.length;
    pruneSelection(targets);

    if (!targets.length) {
      $('listBody').innerHTML = '<div class="empty"><div class="big">还没有代理应用</div><div>点击右上角“新建代理”，填一个 ip:port 就能生成安装包。</div><div style="margin-top:16px"><button class="btn primary" id="emptyNew" type="button">新建第一个代理</button></div></div>';
      var b = $('emptyNew');
      if (b) b.addEventListener('click', function () { startNew(); });
    } else {
      var rows = shown.map(function (t) {
        var sp = t.spec, rt = t.runtime || {};
        var st = statusInfo(rt.state);
        var busy = state.busy[sp.id] || '';
        var op = rt.last_operation;
        var opText = '';
        if (op) {
          var when = fmtTime(op.started_at);
          var result = op.status === 'succeeded' ? '成功' : (op.status === 'running' ? '进行中' : '失败');
          opText = when + ' · ' + result;
          if (op.error) opText += ' · ' + op.error;
        } else {
          opText = '—';
        }
        var url = entryURL(sp.appname, sp.port, sp.path);
        var fn = !!fnConnectHost();
        var lanBlocked = !fn && state.network && state.network.lan === false;
        var label = fn ? url.replace(/^https:\/\//, '') : ':' + (sp.port || '') + (sp.path || '') + '/';
        var entryHtml = url
          ? '<a class="mono entry-link" style="font-size:11.5px;word-break:break-all" href="' + esc(url) + '" data-entry="1" data-url="' + esc(url) + '" target="_blank" rel="noopener">' + esc(label) + '</a>'
          : '<span class="faint">未分配</span>';
        if (url && fn) entryHtml += '<div class="faint" style="font-size:11px;margin-top:3px">FN Connect 应用子域</div>';
        if (url && lanBlocked) entryHtml += '<div class="faint" style="font-size:11px;margin-top:3px">外网访问，端口通常不可达</div>';
        var actions = [];
        if (!busy) {
          if (rt.state === 'running' || rt.state === 'installed_not_running') {
            actions.push('<button class="btn sm" data-act="open" data-id="' + esc(sp.id) + '" data-url="' + esc(url) + '" type="button">打开</button>');
          }
          actions.push('<button class="btn sm" data-act="edit" data-id="' + esc(sp.id) + '" type="button">编辑</button>');
          if (rt.state === 'draft') {
            actions.push('<button class="btn sm" data-act="apply" data-id="' + esc(sp.id) + '" type="button">安装</button>');
          }
          actions.push('<button class="btn sm more" data-act="more" data-id="' + esc(sp.id) + '" type="button" aria-haspopup="menu" aria-expanded="false">更多<span class="caret">▾</span></button>');
        } else {
          actions.push('<span class="faint" style="font-size:12px">处理中…</span>');
        }
        var statusHtml = busy
          ? '<span class="pill info"><span class="spin"></span>' + esc(busy) + '</span>'
          : '<span class="pill ' + st.cls + '"><span class="dot"></span>' + st.text + '</span>' + (rt.needs_reapply ? '<div class="faint" style="font-size:11px;margin-top:3px">待重新应用</div>' : '');
        var checked = state.selected[sp.id] ? ' checked' : '';
        return '<tr class="' + (checked ? 'row-selected' : '') + '">' +
          '<td class="sel-cell"><input type="checkbox" class="row-check" data-sel="' + esc(sp.id) + '"' + checked + (busy ? ' disabled' : '') + ' aria-label="选择 ' + esc(sp.display_name) + '"></td>' +
          '<td class="app-cell" data-label="应用"><div class="app-main"><img class="app-ico" alt="" src="' + esc(targetIconURL(sp)) + '" onerror="' + imgFallback() + '"><div><div class="name">' + esc(sp.display_name) + '</div><div class="id mono">' + esc(sp.appname) + '</div></div></div></td>' +
          '<td class="target-cell" data-label="目标"><div class="mono">' + esc(sp.target_url) + '</div><div class="faint">' + (sp.mode === 'direct' ? '直连 302' : '反向代理') + '</div></td>' +
          '<td data-label="状态">' + statusHtml + '</td>' +
          '<td class="nowrap" data-label="入口">' + entryHtml + '</td>' +
          '<td class="muted" style="font-size:12px;max-width:230px" data-label="最近操作">' + esc(opText) + '</td>' +
          '<td data-label="操作"><div class="row-actions">' + actions.join('') + '</div></td>' +
          '</tr>';
      }).join('');
      var allChecked = targets.length > 0 && selectedIDs().length === targets.length;
      $('listBody').innerHTML = '<div class="table-wrap"><table class="targets"><thead><tr>' +
        '<th class="sel-col"><input type="checkbox" id="selAll"' + (allChecked ? ' checked' : '') + ' aria-label="全选"></th>' +
        '<th>应用</th><th>目标</th><th>状态</th><th>入口</th><th>最近操作</th><th style="text-align:right">操作</th>' +
        '</tr></thead><tbody>' + rows + '</tbody></table></div>';
    }
    renderUnmanaged(un);
    renderSelectionBar();
  }

  function renderUnmanaged(un) {
    var box = $('unmanagedBody');
    if (!box) return;
    if (!un.length) {
      box.innerHTML = '<div class="empty"><div class="big">没有未纳管的应用</div><div>应用中心里的应用都已在托管台中。</div></div>';
      return;
    }
    var rows = un.map(function (u) {
      var icon = apiURL('/api/apps/' + encodeURIComponent(u.appname) + '/icon');
      return '<tr>' +
        '<td class="app-cell" data-label="应用"><div class="app-main"><img class="app-ico" alt="" src="' + esc(icon) + '" onerror="' + imgFallback() + '"><div><div class="name">' + esc(u.display_name || u.appname) + '</div><div class="id mono">' + esc(u.appname) + '</div></div></div></td>' +
        '<td data-label="版本"><span class="mono">' + esc(u.version) + '</span></td>' +
        '<td data-label="状态"><span class="pill neutral"><span class="dot"></span>' + esc(u.status) + '</span></td>' +
        '</tr>';
    }).join('');
    box.innerHTML = '<div class="table-wrap"><table><thead><tr><th>应用</th><th>版本</th><th>状态</th></tr></thead><tbody>' + rows + '</tbody></table></div>';
  }

  function switchListTab(name) {
    state.listTab = name;
    var tabs = document.querySelectorAll('#listTabs .tab');
    for (var i = 0; i < tabs.length; i++) {
      tabs[i].classList.toggle('active', tabs[i].getAttribute('data-ltab') === name);
    }
    if ($('tabManaged')) $('tabManaged').style.display = name === 'managed' ? '' : 'none';
    if ($('tabUnmanaged')) $('tabUnmanaged').style.display = name === 'unmanaged' ? '' : 'none';
    var managed = name === 'managed';
    if ($('importBtn')) $('importBtn').style.display = managed ? '' : 'none';
    if ($('exportBtn')) $('exportBtn').style.display = managed ? '' : 'none';
    if ($('sortBar')) $('sortBar').style.display = managed ? '' : 'none';
  }

  function findTarget(id) {
    var found = null;
    if (window.__lastTargets) {
      window.__lastTargets.forEach(function (t) { if (t.spec.id === id) found = t; });
    }
    return found;
  }

  function loadListCached() {
    return api('/api/targets').then(function (data) {
      window.__lastTargets = data.targets || [];
      renderList(data);
      return data;
    });
  }

  function onListClick(e) {
    var link = e.target.closest('a[data-entry]');
    if (link) {
      e.preventDefault();
      openEntry(link.getAttribute('data-url'));
      return;
    }
    var btn = e.target.closest('button[data-act]');
    if (!btn) return;
    var id = btn.getAttribute('data-id');
    var act = btn.getAttribute('data-act');
    if (act === 'more') {
      openActionMenu(btn, id);
      return;
    }
    runListAction(act, id, btn.getAttribute('data-url') || '');
  }

  // Secondary row actions live in one menu so the table keeps three controls
  // per row on desktop and on mobile cards.
  function closeActionMenu() {
    var menu = document.getElementById('actionMenu');
    if (menu) menu.remove();
    var open = document.querySelectorAll('button[data-act="more"][aria-expanded="true"]');
    for (var i = 0; i < open.length; i++) open[i].setAttribute('aria-expanded', 'false');
  }

  function openActionMenu(btn, id) {
    var existing = document.getElementById('actionMenu');
    var same = !!existing && existing.getAttribute('data-for') === id;
    closeActionMenu();
    if (same) return;
    var target = findTarget(id);
    if (!target) return;
    var sp = target.spec, rt = target.runtime || {};
    var url = entryURL(sp.appname, sp.port, sp.path);
    var items = [];
    var item = function (act, label, cls) {
      return '<button type="button" role="menuitem" data-act="' + act + '" data-id="' + esc(id) + '"' +
        (url ? ' data-url="' + esc(url) + '"' : '') +
        (cls ? ' class="' + cls + '"' : '') + '>' + label + '</button>';
    };
    var canToggle = rt.state === 'running' || rt.state === 'installed_not_running';
    if (rt.state === 'running') items.push(item('stop', '暂停'));
    else if (rt.state === 'installed_not_running') items.push(item('start', '启动'));
    if (canToggle) items.push(item('desktop', sp.no_display ? '显示桌面' : '隐藏桌面'));
    items.push('<div class="menu-sep" role="separator"></div>');
    items.push(item('apply', rt.state === 'draft' ? '安装' : '重新应用'));
    if (rt.last_known_good_path) items.push(item('rollback', '回滚到上一版'));
    items.push('<div class="menu-sep" role="separator"></div>');
    if (rt.package_path) {
      items.push('<a role="menuitem" href="' + apiURL('/api/targets/' + encodeURIComponent(id) + '/package') + '">下载安装包</a>');
    }
    items.push('<a role="menuitem" href="' + apiURL('/api/targets/' + encodeURIComponent(id) + '/export') + '">导出配置</a>');
    items.push('<div class="menu-sep" role="separator"></div>');
    items.push(item('log', '查看日志'));
    items.push(item('delete', '删除应用', 'danger'));

    var menu = document.createElement('div');
    menu.id = 'actionMenu';
    menu.className = 'action-menu';
    menu.setAttribute('role', 'menu');
    menu.setAttribute('data-for', id);
    menu.innerHTML = items.join('');
    document.body.appendChild(menu);

    var rect = btn.getBoundingClientRect();
    var width = menu.offsetWidth || 190;
    var height = menu.offsetHeight || 0;
    var left = Math.max(8, Math.min(rect.right - width, window.innerWidth - width - 8));
    var top = rect.bottom + 6;
    if (height && top + height > window.innerHeight - 8) top = Math.max(8, rect.top - height - 6);
    menu.style.left = left + 'px';
    menu.style.top = top + 'px';
    btn.setAttribute('aria-expanded', 'true');

    menu.addEventListener('click', function (ev) {
      var el = ev.target.closest('[data-act]');
      var act = el ? el.getAttribute('data-act') : '';
      var dataID = el ? el.getAttribute('data-id') : '';
      var dataURL = el ? (el.getAttribute('data-url') || '') : '';
      closeActionMenu();
      if (act) runListAction(act, dataID, dataURL);
    });
    var first = menu.querySelector('[data-act]');
    if (first) first.focus();
  }

  function runListAction(act, id, url) {
    if (act === 'open') {
      var t = findTarget(id);
      openEntry(url || (t ? entryURL(t.spec.appname, t.spec.port, t.spec.path) : ''));
    } else if (act === 'edit') {
      var t2 = findTarget(id);
      if (t2) startEdit(t2);
    } else if (act === 'start' || act === 'stop') {
      if (!findTarget(id)) return;
      state.busy[id] = act === 'start' ? '启动中…' : '暂停中…';
      renderList(window.__lastList);
      api('/api/targets/' + id + '/' + act, { method: 'POST', body: {} }).then(function () {
        delete state.busy[id];
        toast(act === 'start' ? '已启动' : '已暂停');
        return loadListCached();
      }).catch(function (err) {
        delete state.busy[id];
        toast(msgOf(err), true);
        loadListCached();
      });
    } else if (act === 'desktop') {
      var dt = findTarget(id);
      if (!dt) return;
      var hidden = !dt.spec.no_display;
      if (!confirm((hidden ? '隐藏' : '显示') + '桌面需要重新生成并安装应用，期间应用会短暂停止。继续？')) return;
      state.busy[id] = hidden ? '隐藏桌面…' : '显示桌面…';
      renderList(window.__lastList);
      api('/api/targets/' + id + '/desktop', { method: 'POST', body: { hidden: hidden } }).then(function (r) {
        if (r && r.operation_id) return waitOperation(r.operation_id);
        return null;
      }).then(function (op) {
        delete state.busy[id];
        if (op && op.status === 'failed') {
          toast('操作失败：' + (op.error || '未知错误'), true);
        } else {
          toast(hidden ? '已隐藏桌面' : '已显示桌面');
        }
        return loadListCached();
      }).catch(function (err) {
        delete state.busy[id];
        toast(msgOf(err), true);
        loadListCached();
      });
    } else if (act === 'apply') {
      if (!confirm('将重新生成安装包并安装。已安装的同名应用会先卸载，继续？')) return;
      applyTarget(id, '');
    } else if (act === 'rollback') {
      if (!confirm('用上一版安装包重装，继续？')) return;
      postOp('/api/targets/' + id + '/rollback').then(function (r) {
        return waitOperation(r.operation_id);
      }).then(function (op) {
        if (op && op.status === 'failed') toast('回滚失败：' + (op.error || '未知错误'), true);
        else toast('回滚完成');
        return loadListCached();
      }).catch(function (err) { toast(msgOf(err), true); });
    } else if (act === 'delete') {
      if (!confirm('卸载应用并删除托管记录？安装包也会删除。')) return;
      deleteTargets([id]);
    } else if (act === 'log') {
      showLog(id);
    }
  }

  // Deleting used to feel dead for several seconds: the POST only starts the
  // uninstall and the row kept its old buttons until the operation finished.
  // Mark the selected rows busy immediately, then poll quickly for the result.
  function deleteTargets(ids) {
    if (!ids.length) return Promise.resolve();
    ids.forEach(function (id) { state.busy[id] = '正在卸载'; });
    state.selected = {};
    if (window.__lastList) renderList(window.__lastList);
    var failed = [];
    var done = 0;
    var chain = Promise.resolve();
    ids.forEach(function (id) {
      chain = chain.then(function () {
        return api('/api/targets/' + id + '/delete', { method: 'POST', body: {} }).then(function (r) {
          return waitOperation(r.operation_id, 700);
        }).then(function (op) {
          if (op && op.status === 'failed') failed.push(op.error || '未知错误');
          delete state.busy[id];
          done++;
          // Refresh after every single delete so finished rows leave the table
          // immediately instead of lingering as "running" until the batch ends.
          return loadListCached();
        }).catch(function (err) {
          failed.push(msgOf(err));
          delete state.busy[id];
          done++;
          return loadListCached().catch(function () {});
        });
      });
    });
    return chain.then(function () {
      if (failed.length) toast('删除完成，但有 ' + failed.length + ' 个失败：' + failed[0], true);
      else toast(done > 1 ? '已删除 ' + done + ' 个应用' : '已删除');
    });
  }

  function onListChange(e) {
    var el = e.target;
    if (!el || !el.type || el.type !== 'checkbox') return;
    if (el.id === 'selAll') {
      var on = el.checked;
      (window.__lastTargets || []).forEach(function (t) {
        if (state.busy[t.spec.id]) return;
        state.selected[t.spec.id] = on;
      });
      if (window.__lastList) renderList(window.__lastList);
      return;
    }
    var id = el.getAttribute('data-sel');
    if (!id) return;
    state.selected[id] = el.checked;
    var row = el.closest('tr');
    if (row) row.classList.toggle('row-selected', el.checked);
    var all = $('selAll');
    if (all) {
      var total = (window.__lastTargets || []).filter(function (t) { return !state.busy[t.spec.id]; }).length;
      all.checked = total > 0 && selectedIDs().length === total;
    }
    renderSelectionBar();
  }

  function onSelectionClick(e) {
    var el = e.target.closest('button');
    if (!el) return;
    if (el.id === 'selClear') {
      state.selected = {};
      if (window.__lastList) renderList(window.__lastList);
      return;
    }
    if (el.id === 'selDelete') {
      var ids = selectedIDs();
      if (!ids.length) return;
      if (!confirm('卸载选中的 ' + ids.length + ' 个应用并删除托管记录？安装包也会删除。')) return;
      deleteTargets(ids).catch(function (err) { toast(msgOf(err), true); });
    }
  }

  function postOp(path) {
    return api(path, { method: 'POST', body: {} }).then(function (r) {
      toast('操作已开始');
      return r;
    });
  }

  function applyTarget(id, kind) {
    var t = findTarget(id);
    if (t && state.tab !== 'wizard') fillForm(t);
    state.editId = id;
    if (t) { state.lastOpAppName = t.spec.appname; state.lastOpPort = t.spec.port; }
    api('/api/targets/' + id + '/apply', { method: 'POST', body: { kind: kind || '' } }).then(function (r) {
      switchTab('wizard');
      showStep(4);
      showProgress(r.operation_id);
    }).catch(function (err) {
      toast(msgOf(err), true);
    });
  }

  function showLog(id) {
    api('/api/targets/' + id + '/log?lines=300').then(function (d) {
      openModal('最近日志', '<pre class="log">' + esc((d.lines || []).join('\n')) + '</pre>', []);
    }).catch(function (err) { toast(msgOf(err), true); });
  }

  function openModal(title, bodyHTML, buttons) {
    var root = $('modalRoot');
    var foot = (buttons || []).map(function (b, i) {
      return '<button class="btn ' + (b.cls || '') + '" data-mi="' + i + '" type="button">' + esc(b.label) + '</button>';
    }).join('');
    root.innerHTML = '<div class="modal-back"><div class="modal"><div class="modal-head"><h3>' + esc(title) + '</h3><button class="btn sm ghost" data-close="1" type="button">关闭</button></div><div class="modal-body">' + bodyHTML + '</div>' + (foot ? '<div class="modal-foot">' + foot + '</div>' : '') + '</div></div>';
    root.querySelector('[data-close]').addEventListener('click', closeModal);
    root.querySelector('.modal-back').addEventListener('click', function (e) { if (e.target === this) closeModal(); });
    (buttons || []).forEach(function (b, i) {
      var el = root.querySelector('[data-mi="' + i + '"]');
      if (el) el.addEventListener('click', function () { (b.onClick || function (close) { close(); })(closeModal); });
    });
  }
  function closeModal() { $('modalRoot').innerHTML = ''; }

  // --- bulk import -------------------------------------------------------
  function openImport() {
    state.importPlan = null;
    openModal('批量导入目标',
      '<div class="alert info">JSON 里每个对象是一个目标，字段与“新建代理”一致：<span class="mono">target_url</span> 必填，<span class="mono">appname</span> 可省略（按全局前后缀自动生成）。图标用 <span class="mono">icon</span> 字段：可填 base64 data URL，也可填 NAS 上的绝对路径（如 <span class="mono">/vol1/1000/icons/ha.png</span>）。与已有 appname 冲突的条目会跳过，不会覆盖。</div>' +
      '<div class="field" style="margin-top:12px"><label for="impFile">选择 JSON 文件</label><input id="impFile" type="file" accept=".json,application/json"></div>' +
      '<div class="field"><label for="impText">或直接粘贴</label><textarea id="impText" class="textarea mono" rows="10" spellcheck="false" placeholder="粘贴或选择 JSON 文件"></textarea><div class="help">也接受顶层是数组的文件。示例见仓库 docs/examples/import-targets.json。</div></div>' +
      '<div class="field"><label style="display:flex;align-items:center;gap:8px;font-weight:normal"><input id="impSettings" type="checkbox" style="width:auto;margin:0"> 同时还原全局设置（应用标识前后缀、默认 DNS）</label><div class="help">备份文件里带 settings 块；勾选会用文件里的值覆盖当前设置。只导目标时忽略。</div></div>' +
      '<div id="impResult"></div>',
      [
        { label: '预览', onClick: function () { previewImport(); } },
        { label: '开始导入', cls: 'primary', onClick: function () { startImport(); } }
      ]);
    var f = $('impFile');
    if (f) f.addEventListener('change', onImportFile);
    var cb = $('impSettings');
    if (cb) cb.addEventListener('change', function () {
      if (state.importPlan && document.getElementById('impResult')) {
        $('impResult').innerHTML = renderImportPlan(state.importPlan);
      }
    });
  }

  function onImportFile() {
    var input = $('impFile');
    if (!input || !input.files || !input.files.length) return;
    var reader = new FileReader();
    reader.onload = function () {
      var ta = $('impText');
      if (ta) ta.value = String(reader.result || '');
      toast('已读入 ' + input.files[0].name);
    };
    reader.readAsText(input.files[0]);
  }

  function importText() {
    var ta = $('impText');
    return ta ? ta.value.trim() : '';
  }

  function previewImport() {
    var text = importText();
    var box = $('impResult');
    if (!text) { toast('先选择文件或粘贴 JSON', true); return; }
    box.innerHTML = '<div class="muted" style="margin-top:12px">正在预检…</div>';
    api('/api/import/preview', { method: 'POST', body: { text: text } }).then(function (plan) {
      state.importPlan = plan;
      box.innerHTML = renderImportPlan(plan);
    }).catch(function (e) {
      state.importPlan = null;
      box.innerHTML = '<div class="alert bad" style="margin-top:12px">' + esc(msgOf(e)) + '</div>';
    });
  }

  function importActionPill(action) {
    if (action === 'create') return '<span class="pill ok"><span class="dot"></span>新建</span>';
    if (action === 'adopt') return '<span class="pill warn"><span class="dot"></span>接管</span>';
    return '<span class="pill neutral"><span class="dot"></span>跳过</span>';
  }

  function renderImportPlan(plan) {
    var rows = (plan.rows || []).map(function (r) {
      return '<tr>' +
        '<td class="mono">' + esc(r.index) + '</td>' +
        '<td>' + importActionPill(r.action) + '</td>' +
        '<td class="mono">' + esc(r.appname) + '</td>' +
        '<td>' + esc(r.display_name) + '</td>' +
        '<td class="mono">' + esc(r.target_url) + '</td>' +
        '<td class="mono">' + (r.port ? esc(r.port) : '自动') + '</td>' +
        '<td class="faint" style="font-size:12px">' + esc(r.reason || '') + '</td>' +
        '</tr>';
    }).join('');
    var wantSettings = !!(document.getElementById('impSettings') && $('impSettings').checked);
    var counts = '将新建 <b>' + (plan.create || 0) + '</b> 个';
    if (plan.adopt) counts += '，接管并重装 <b>' + plan.adopt + '</b> 个';
    counts += '，跳过 <b>' + plan.skip + '</b> 个';
    var head = '<div class="alert ' + ((plan.create || plan.adopt) ? 'info' : 'warn') + '" style="margin-top:12px">' + counts + '。确认无误后点“开始导入”。</div>';
    if (plan.settings) {
      head += '<div class="alert info" style="margin-top:8px">文件里带了全局设置' +
        (plan.settings.appname_prefix ? '：前缀 <span class="mono">' + esc(plan.settings.appname_prefix) + '</span>' : '') +
        (plan.settings.dns_server ? '，默认 DNS <span class="mono">' + esc(plan.settings.dns_server) + '</span>' : '') +
        (wantSettings ? '，导入时会一并还原。' : '，当前未勾选还原，只导入目标。') + '</div>';
    }
    return head + '<table style="margin-top:8px"><thead><tr><th>#</th><th>动作</th><th>appname</th><th>名称</th><th>目标</th><th>端口</th><th>原因</th></tr></thead><tbody>' + rows + '</tbody></table>';
  }

  function startImport() {
    var text = importText();
    if (!text) { toast('先选择文件或粘贴 JSON', true); return; }
    if (!state.importPlan) { toast('先点“预览”确认要导入的条目', true); return; }
    if (!state.importPlan.create && !state.importPlan.adopt) { toast('没有可导入的条目', true); return; }
    var box = $('impResult');
    var restoreSettings = !!(document.getElementById('impSettings') && $('impSettings').checked);
    box.innerHTML = '<div class="muted" style="margin-top:12px">正在创建目标并排队安装…</div>';
    api('/api/import', { method: 'POST', body: { text: text, install: true, restore_settings: restoreSettings } }).then(function (view) {
      renderBatch(view);
      if (view.id && view.status !== 'done') pollBatch(view.id);
      if (view.status === 'done') finishBatch(view);
    }).catch(function (e) {
      box.innerHTML = '<div class="alert bad" style="margin-top:12px">' + esc(msgOf(e)) + '</div>';
    });
  }

  function batchStatePill(stateName) {
    var map = {
      pending: ['排队中', 'neutral'],
      probing: ['检测目标', 'info'],
      installing: ['安装中', 'info'],
      running: ['完成', 'ok'],
      failed: ['失败', 'bad'],
      draft: ['未安装（目标不可达）', 'warn']
    };
    var v = map[stateName] || [stateName || '未知', 'neutral'];
    return '<span class="pill ' + v[1] + '"><span class="dot"></span>' + v[0] + '</span>';
  }

  function renderBatch(view) {
    var box = $('impResult');
    if (!box) return;
    var rows = (view.items || []).map(function (it, i) {
      return '<tr>' +
        '<td class="mono">' + esc(it.index || i + 1) + '</td>' +
        '<td class="mono">' + esc(it.appname) + '</td>' +
        '<td>' + esc(it.display_name) + '</td>' +
        '<td class="mono">' + esc(it.target_url) + '</td>' +
        '<td class="mono">' + (it.port ? esc(it.port) : '') + '</td>' +
        '<td>' + batchStatePill(it.state) + '</td>' +
        '<td class="faint" style="font-size:12px;max-width:260px">' + esc(it.error || '') + '</td>' +
        '</tr>';
    }).join('');
    var skipped = (view.skipped || []).map(function (r) {
      return '<li><span class="mono">' + esc(r.appname) + '</span> — ' + esc(r.reason || '') + '</li>';
    }).join('');
    var head = '<div class="alert ' + (view.status === 'done' && !view.failed ? 'info' : 'warn') + '" style="margin-top:12px">' +
      (view.status === 'done' ? '批量导入结束' : '正在执行') + '：共 ' + view.total + ' 个，完成 ' + (view.done || 0) + ' 个' +
      (view.failed ? '，失败 <b>' + view.failed + '</b> 个' : '') + '。</div>';
    var tail = skipped ? '<div class="field" style="margin-top:12px"><label>跳过的条目</label><ul class="muted" style="margin:6px 0 0 18px;font-size:12.5px">' + skipped + '</ul></div>' : '';
    box.innerHTML = head + '<table style="margin-top:8px"><thead><tr><th>#</th><th>appname</th><th>名称</th><th>目标</th><th>端口</th><th>状态</th><th>说明</th></tr></thead><tbody>' + rows + '</tbody></table>' + tail;
  }

  function pollBatch(id) {
    api('/api/import/' + encodeURIComponent(id)).then(function (view) {
      if (!document.getElementById('impResult')) return;
      renderBatch(view);
      if (view.status === 'done') { finishBatch(view); return; }
      setTimeout(function () { pollBatch(id); }, 1200);
    }).catch(function () {
      if (document.getElementById('impResult')) setTimeout(function () { pollBatch(id); }, 2500);
    });
  }

  function finishBatch(view) {
    loadListCached().catch(function () {});
    loadSettings().catch(function () {});
    var okCount = (view.done || 0) - (view.failed || 0);
    if (view.failed) toast('导入完成：成功 ' + okCount + ' 个，失败 ' + view.failed + ' 个', true);
    else toast('导入完成：' + okCount + ' 个应用已运行');
  }

  function switchTab(name) {
    state.tab = name;
    $('listView').style.display = name === 'list' ? '' : 'none';
    $('wizardView').style.display = name === 'wizard' ? '' : 'none';
    if (name === 'list') renderNetBanner();
  }

  function setIconPreview(src) {
    var img = $('iconPreview');
    if (img) img.src = src;
  }

  function defaultIconURL() { return apiURL('/api/default-icon'); }

  function iconDataURLBytes(url) {
    var i = url.indexOf(',');
    if (i < 0) return 0;
    return Math.floor((url.length - i - 1) * 3 / 4);
  }

  // Draws the image at most maxSide px on its long edge. Used to shrink large
  // uploads in the browser before they travel to the manager.
  function drawIconDataURL(img, w, h, maxSide) {
    var scale = maxSide / Math.max(w, h);
    if (scale > 1) scale = 1;
    var cw = Math.max(1, Math.round(w * scale));
    var ch = Math.max(1, Math.round(h * scale));
    var canvas = document.createElement('canvas');
    canvas.width = cw;
    canvas.height = ch;
    var ctx = canvas.getContext('2d');
    if (!ctx) return '';
    ctx.imageSmoothingEnabled = true;
    ctx.imageSmoothingQuality = 'high';
    ctx.drawImage(img, 0, 0, cw, ch);
    return canvas.toDataURL('image/png');
  }

  function readIconFile(file, done, fail) {
    var reader = new FileReader();
    reader.onload = function () { done(String(reader.result || '')); };
    reader.onerror = function () { fail('读取图片失败，请重试'); };
    reader.readAsDataURL(file);
  }

  // Large or high-resolution images are scaled down in the browser so the
  // request stays under the manager's 2MiB limit; small ones are left alone
  // and upscaled server-side.
  function prepareIconFile(file, done, fail) {
    if (file.size > 20 * 1024 * 1024) {
      fail('图片不能超过 20MB');
      return;
    }
    var objectURL = URL.createObjectURL(file);
    var img = new Image();
    img.onload = function () {
      var w = img.naturalWidth || img.width;
      var h = img.naturalHeight || img.height;
      URL.revokeObjectURL(objectURL);
      if (file.size <= 2 * 1024 * 1024 && Math.max(w, h) <= 1024) {
        readIconFile(file, done, fail);
        return;
      }
      var sizes = [1024, 512, 256];
      for (var i = 0; i < sizes.length; i++) {
        var out = drawIconDataURL(img, w, h, sizes[i]);
        if (out && iconDataURLBytes(out) <= 2 * 1024 * 1024) {
          done(out);
          return;
        }
      }
      fail('图片压缩后仍然太大，请换一张');
    };
    img.onerror = function () {
      URL.revokeObjectURL(objectURL);
      if (file.size <= 2 * 1024 * 1024) {
        readIconFile(file, done, fail);
        return;
      }
      fail('这张图片无法在浏览器里读取，请换一张或改用 NAS 路径');
    };
    img.src = objectURL;
  }

  function onIconPick() {
    var fileInput = $('iconFile');
    var errBox = $('iconError');
    if (!fileInput || !fileInput.files || !fileInput.files.length) return;
    var file = fileInput.files[0];
    errBox.textContent = '';
    var name = String(file.name || '').toLowerCase();
    var knownExt = /.(png|jpe?g|webp|bmp|gif|ico)$/.test(name);
    if (!knownExt && String(file.type || '').indexOf('image/') !== 0) {
      errBox.textContent = '只支持 PNG/JPEG/WebP/BMP/GIF/ICO 图片';
      fileInput.value = '';
      return;
    }
    prepareIconFile(file, function (dataURL) {
      state.iconData = dataURL;
      state.iconRemove = false;
      state.iconFetched = false;
      state.iconLibrary = false;
      state.iconNasPath = '';
      state.iconURL = '';
      setIconPreview(state.iconData);
      errBox.textContent = '';
    }, function (msg) {
      errBox.textContent = msg;
      fileInput.value = '';
    });
  }

  // Reads an icon file that already lives on the NAS. The manager resolves
  // the absolute path and returns a normalized 256px PNG data URL.
  function onIconNas() {
    openModal('从 NAS 读取图标',
      '<div class="field" style="margin-bottom:12px"><label for="iconNasPath">图片路径</label><input id="iconNasPath" class="input mono" placeholder="/vol1/1000/icons/home-assistant.png" autocomplete="off" spellcheck="false"><div class="help">可以直接填绝对路径，也可以从下面的存储空间里选一张图片；单个文件最大 20MiB，任意尺寸会自动缩放到 256×256。</div></div>' +
      '<div class="file-browser">' +
      '<div class="fb-bar"><button id="fbUp" class="btn sm" type="button" disabled>上一级</button><span id="fbPath" class="mono faint">存储空间</span></div>' +
      '<div id="fbList" class="fb-list"><div class="fb-empty">加载中…</div></div>' +
      '</div>' +
      '<div id="iconNasError" class="error"></div>',
      [
        { label: '取消' },
        { label: '读取', cls: 'primary', onClick: function (close) { readIconFromNas(close); } }
      ]);
    var input = $('iconNasPath');
    if (input) {
      if (state.iconNasPath) input.value = state.iconNasPath;
      setTimeout(function () { input.focus(); }, 30);
    }
    if ($('fbUp')) {
      $('fbUp').addEventListener('click', function () {
        var parent = this.getAttribute('data-parent') || '';
        loadNasDir(parent);
      });
    }
    if ($('fbList')) {
      $('fbList').addEventListener('click', function (ev) {
        var row = ev.target.closest('.fb-row');
        if (!row) return;
        if (row.getAttribute('data-fb-dir') === '1') {
          loadNasDir(row.getAttribute('data-fb-path'));
          return;
        }
        var rows = this.querySelectorAll('.fb-row.sel');
        for (var i = 0; i < rows.length; i++) rows[i].classList.remove('sel');
        row.classList.add('sel');
        if ($('iconNasPath')) $('iconNasPath').value = row.getAttribute('data-fb-path');
        if ($('iconNasError')) $('iconNasError').textContent = '';
      });
    }
    loadNasDir('');
  }

  function fbIcon(dir) {
    if (dir) {
      return '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linejoin="round" aria-hidden="true"><path d="M3 6.5h6l2 2h10v10H3z"/></svg>';
    }
    return '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linejoin="round" aria-hidden="true"><rect x="3.5" y="4.5" width="17" height="15" rx="2"/><path d="m6 16 4-4 3 3 2-2 3 3"/><circle cx="9" cy="9" r="1.3" fill="currentColor" stroke="none"/></svg>';
  }

  function fbSize(n) {
    if (!n) return '';
    if (n >= 1024 * 1024) return (n / (1024 * 1024)).toFixed(1) + ' MB';
    return Math.max(1, Math.round(n / 1024)) + ' KB';
  }

  function loadNasDir(path) {
    var list = $('fbList');
    if (!list) return;
    list.innerHTML = '<div class="fb-empty">加载中…</div>';
    api('/api/nas-files?path=' + encodeURIComponent(path || '')).then(function (d) {
      if (!$('fbList')) return;
      var up = $('fbUp');
      if (up) {
        up.setAttribute('data-parent', d.parent || '');
        up.disabled = !d.parent;
      }
      if ($('fbPath')) $('fbPath').textContent = d.roots ? '存储空间' : d.path;
      var entries = d.entries || [];
      if (!entries.length) {
        list.innerHTML = '<div class="fb-empty">这里没有图片</div>';
        return;
      }
      list.innerHTML = entries.map(function (e) {
        var meta = e.dir ? '文件夹' : fbSize(e.size);
        return '<button class="fb-row" type="button" data-fb-dir="' + (e.dir ? '1' : '0') + '" data-fb-path="' + esc(e.path) + '">' +
          fbIcon(e.dir) +
          '<span class="fb-name">' + esc(e.name) + '</span>' +
          '<span class="fb-kind mono">' + esc(meta) + '</span>' +
          '</button>';
      }).join('');
      var selected = $('iconNasPath') ? $('iconNasPath').value.trim() : '';
      if (selected) {
        var rows = list.querySelectorAll('.fb-row');
        for (var i = 0; i < rows.length; i++) {
          if (rows[i].getAttribute('data-fb-path') === selected) rows[i].classList.add('sel');
        }
      }
    }).catch(function (err) {
      if ($('fbList')) $('fbList').innerHTML = '<div class="fb-empty err">' + esc(msgOf(err)) + '</div>';
    });
  }

  function readIconFromNas(close) {
    var input = $('iconNasPath');
    var errBox = $('iconNasError');
    var path = input ? input.value.trim() : '';
    if (!path) {
      if (errBox) errBox.textContent = '请填写 NAS 上的图片路径';
      return;
    }
    if (errBox) errBox.textContent = '';
    api('/api/icon-file', { method: 'POST', body: { path: path } }).then(function (res) {
      if (!res || !res.icon_data) throw new Error('没有返回图标');
      state.iconData = res.icon_data;
      state.iconRemove = false;
      state.iconFetched = false;
      state.iconLibrary = false;
      state.iconNasPath = path;
      state.iconURL = '';
      setIconPreview(state.iconData);
      $('iconError').textContent = '';
      close();
      toast('已从 NAS 读取图标');
    }).catch(function (err) {
      if (errBox) errBox.textContent = msgOf(err);
    });
  }

  // Downloads an icon straight from an http(s) address. The manager fetches it
  // (not the browser) so LAN-only images behind the NAS also work.
  function onIconURL() {
    openModal('从网络地址读取图标',
      '<div class="field"><label for="iconUrlInput">图片地址</label><input id="iconUrlInput" class="input mono" placeholder="https://example.com/icon.png" autocomplete="off" spellcheck="false"><div class="help">http/https 直链；PNG/JPEG/WebP/BMP/GIF/ICO 均可，任意尺寸会缩放到 256×256，最大 20MiB。内网图片也可以，回环地址需要先勾选“允许本机目标”。</div></div>' +
      '<div id="iconUrlError" class="error"></div>',
      [
        { label: '取消' },
        { label: '读取', cls: 'primary', onClick: function (close) { readIconFromURL(close); } }
      ]);
    var input = $('iconUrlInput');
    if (input) {
      input.value = state.iconURL || '';
      setTimeout(function () { input.focus(); }, 30);
    }
  }

  function readIconFromURL(close) {
    var input = $('iconUrlInput');
    var errBox = $('iconUrlError');
    var url = input ? input.value.trim() : '';
    if (!url) {
      if (errBox) errBox.textContent = '请填写图片地址';
      return;
    }
    if (errBox) errBox.textContent = '';
    api('/api/icon-url', {
      method: 'POST',
      body: {
        url: url,
        dns_server: $('dns_server').value.trim(),
        skip_tls_verify: $('skip_tls_verify').checked,
        allow_loopback: $('allow_loopback').checked
      }
    }).then(function (res) {
      if (!res || !res.icon_data) throw new Error('没有返回图标');
      state.iconData = res.icon_data;
      state.iconRemove = false;
      state.iconFetched = false;
      state.iconLibrary = false;
      state.iconNasPath = '';
      state.iconURL = res.url || url;
      setIconPreview(state.iconData);
      $('iconError').textContent = '';
      close();
      toast('已从网络地址读取图标');
    }).catch(function (err) {
      if (errBox) errBox.textContent = msgOf(err);
    });
  }

  // Fetches the target's own icon; the request is only made when the operator
  // presses the button, never while typing.
  function onIconFetch() {
    var box = $('iconError');
    var btn = $('iconFetch');
    var target = $('target_url').value.trim();
    box.textContent = '';
    if (!target) {
      box.textContent = '先在第 1 步填写目标地址';
      return;
    }
    btn.disabled = true;
    var label = btn.textContent;
    btn.textContent = '获取中…';
    api('/api/favicon', {
      method: 'POST',
      body: {
        target_url: target,
        dns_server: $('dns_server').value.trim(),
        skip_tls_verify: $('skip_tls_verify').checked,
        allow_loopback: $('allow_loopback').checked
      }
    }).then(function (res) {
      if (!res || !res.icon_data) throw new Error('目标没有返回图标');
      state.iconData = res.icon_data;
      state.iconRemove = false;
      state.iconFetched = true;
      state.iconLibrary = false;
      state.iconNasPath = '';
      state.iconURL = '';
      setIconPreview(state.iconData);
      box.textContent = '';
    }).catch(function (err) {
      box.textContent = '获取图标失败：' + msgOf(err);
    }).then(function () {
      btn.disabled = false;
      btn.textContent = label;
    });
  }

  // Looks the icon up in dashboard-icons, the fallback watchcow uses when a
  // site only ships a tiny favicon.
  function onIconLibrary() {
    var box = $('iconError');
    var btn = $('iconLibrary');
    var appname = $('appname').value.trim();
    var display = $('display_name').value.trim();
    box.textContent = '';
    if (!appname && !display) {
      box.textContent = '先在第 2 步填写显示名称或应用标识';
      return;
    }
    btn.disabled = true;
    var label = btn.textContent;
    btn.textContent = '查找中…';
    api('/api/icon-library', {
      method: 'POST',
      body: {
        appname: appname,
        display_name: display,
        dns_server: $('dns_server').value.trim()
      }
    }).then(function (res) {
      if (!res || !res.icon_data) throw new Error('图标库里没有匹配的图标');
      state.iconData = res.icon_data;
      state.iconRemove = false;
      state.iconFetched = false;
      state.iconLibrary = true;
      state.iconNasPath = '';
      state.iconURL = '';
      setIconPreview(state.iconData);
      box.textContent = res.slug ? '图标库命中：' + res.slug : '';
    }).catch(function (err) {
      box.textContent = '图标库里没找到：' + msgOf(err);
    }).then(function () {
      btn.disabled = false;
      btn.textContent = label;
    });
  }

  function onIconReset() {
    state.iconData = '';
    state.iconFetched = false;
    state.iconLibrary = false;
    state.iconNasPath = '';
    state.iconURL = '';
    state.iconRemove = !!state.editId && state.editHasIcon;
    $('iconFile').value = '';
    $('iconError').textContent = '';
    setIconPreview(defaultIconURL());
  }

  function resetForm() {
    state.editId = null;
    state.originalAppname = '';
    state.appnameTouched = false;
    state.mode = 'reverse';
    state.lastPackage = null;
    state.editPort = 0;
    state.editVolume = '';
    state.maxStep = 1;
    state.editHasIcon = false;
    state.iconData = '';
    state.iconRemove = false;
    state.iconFetched = false;
    state.iconLibrary = false;
    state.iconNasPath = '';
    state.iconURL = '';
    $('iconFile').value = '';
    $('iconError').textContent = '';
    setIconPreview(defaultIconURL());
    $('target_url').value = '';
    $('display_name').value = '';
    $('appname').value = '';
    $('appname').disabled = false;
    if (state.volumesLoaded && $('install_volume').options.length) $('install_volume').selectedIndex = 0;
    $('description').value = '';
    $('version').value = '1.0.0';
    $('entry_title').value = '';
    $('path').value = '';
    $('ui_type').value = 'url';
    $('all_users').checked = false;
    $('no_display').checked = false;
    $('skip_tls_verify').checked = false;
    $('allow_loopback').checked = false;
    $('lan_direct').checked = true;
    $('dns_server').value = state.settings.dns_server || '';
    $('auth_on').checked = false;
    $('authFields').style.display = 'none';
    $('auth_user').value = '';
    $('auth_pass').value = '';
    $('targetError').textContent = '';
    $('testResult').innerHTML = '';
    $('targetNote').style.display = 'none';
    $('targetNote').textContent = '';
    $('targetLocalNote').style.display = 'none';
    $('targetLocalNote').textContent = '';
    $('applyBox').style.display = 'none';
    $('applyAlert').innerHTML = '';
    $('applyLinks').innerHTML = '';
    setMode('reverse');
    if (!state.volumesLoaded) loadVolumes();
    showStep(1);
  }

  function startNew() {
    switchTab('wizard');
    $('wizardTitle').textContent = '新建代理';
    $('wizardSub').textContent = '填一个 ip:port，生成并安装一个独立的代理应用。';
    resetForm();
  }

  function startEdit(t) {
    switchTab('wizard');
    $('wizardTitle').textContent = '编辑代理';
    $('wizardSub').textContent = '修改会重新生成安装包并重装；应用标识首次安装后不可更改。';
    fillForm(t);
  }

  function fillForm(t) {
    resetForm();
    if (!t) return;
    state.editId = t.spec.id;
    state.originalAppname = t.spec.appname;
    state.editPort = t.spec.port || 0;
    state.editVolume = t.spec.install_volume || '1';
    state.editHasIcon = !!t.spec.has_icon;
    if (state.editHasIcon) {
      setIconPreview(apiURL('/api/targets/' + encodeURIComponent(t.spec.id) + '/icon?v=' + Date.now()));
    }
    state.appnameTouched = true;
    state.lastOpAppName = t.spec.appname;
    state.lastOpPort = t.spec.port || 0;
    $('target_url').value = t.spec.target_url;
    $('display_name').value = t.spec.display_name;
    $('appname').value = t.spec.appname;
    $('appname').disabled = true;
    $('description').value = t.spec.description || '';
    $('version').value = t.spec.version || '1.0.0';
    $('entry_title').value = t.spec.entry_title || '';
    $('path').value = t.spec.path || '';
    $('ui_type').value = t.spec.ui_type || 'url';
    $('install_volume').value = t.spec.install_volume || '1';
    $('all_users').checked = !!t.spec.all_users;
    $('no_display').checked = !!t.spec.no_display;
    $('skip_tls_verify').checked = !!t.spec.skip_tls_verify;
    $('allow_loopback').checked = !!t.spec.allow_loopback;
    $('lan_direct').checked = !!t.spec.lan_direct;
    $('dns_server').value = t.spec.dns_server || '';
    if (t.spec.basic_auth) {
      $('auth_on').checked = true;
      $('auth_user').value = t.spec.basic_auth.username || '';
      $('authFields').style.display = '';
    }
    setMode(t.spec.mode || 'reverse');
    $('targetNote').style.display = '';
    $('targetNote').textContent = '编辑中：目标地址可以直接改；保存后会重新生成安装包并重装这个代理应用，appname 与入口端口保持不变。';
    onTargetInput();
    showStep(1);
  }

  function showStep(n) {
    state.step = n;
    if (n > (state.maxStep || 1)) state.maxStep = n;
    for (var i = 1; i <= 4; i++) {
      var sec = $('wzStep' + i);
      if (sec) sec.style.display = i === n ? '' : 'none';
    }
    var steps = document.querySelectorAll('#stepRail .step');
    for (var j = 0; j < steps.length; j++) {
      var k = Number(steps[j].getAttribute('data-step'));
      steps[j].classList.toggle('active', k === n);
      steps[j].classList.toggle('done', k < n);
    }
    $('backBtn').style.visibility = n > 1 ? 'visible' : 'hidden';
    $('nextBtn').textContent = n === 4 ? '生成并安装' : '下一步';
    if (n === 4) renderSummary();
  }

  function setMode(m) {
    state.mode = m;
    var cards = document.querySelectorAll('.mode-card');
    for (var i = 0; i < cards.length; i++) {
      cards[i].classList.toggle('sel', cards[i].getAttribute('data-mode') === m);
    }
    var reverse = m === 'reverse';
    $('reverseOnly1').style.display = reverse ? '' : 'none';
    $('reverseOnly2').style.display = reverse ? '' : 'none';
    if (!reverse) {
      $('auth_on').checked = false;
      $('authFields').style.display = 'none';
      $('lan_direct').checked = false;
    }
  }

  function loadVolumes() {
    api('/api/volumes').then(function (d) {
      var sel = $('install_volume');
      var list = d.volumes || [d.default || '1'];
      var want = state.editVolume || sel.value;
      sel.innerHTML = '';
      list.forEach(function (v) {
        var o = document.createElement('option');
        o.value = v;
        o.textContent = '卷 ' + v + (v === d.default ? '（默认）' : '');
        sel.appendChild(o);
      });
      sel.value = (want && list.indexOf(String(want)) >= 0) ? String(want) : (d.default || '1');
      state.volumesLoaded = true;
    }).catch(function () {});
  }

  function randHex4() {
    var a = new Uint8Array(2);
    crypto.getRandomValues(a);
    return Array.prototype.map.call(a, function (b) { return b.toString(16).padStart(2, '0'); }).join('');
  }

  function slugify(s) {
    return String(s || '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 18);
  }

  function suggestAppName() {
    if (state.appnameTouched || state.editId) return;
    var base = slugify($('display_name').value) || 'app';
    var prefix = typeof state.settings.appname_prefix === 'string' ? state.settings.appname_prefix : 'proxy.';
    var suffix = typeof state.settings.appname_suffix === 'string' ? state.settings.appname_suffix : '';
    var room = 27 - prefix.length - suffix.length;
    if (room < 1) {
      prefix = 'proxy.';
      suffix = '';
      room = 21;
    }
    base = base.slice(0, room);
    var name = prefix + base + suffix;
    if (!validAppName(name)) name = prefix + 'app' + suffix;
    $('appname').value = name.slice(0, 27) + '.' + randHex4();
  }

  function targetError() {
    var raw = $('target_url').value.trim();
    if (!raw) return '请填写目标地址';
    var withScheme = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(raw) ? raw : 'http://' + raw;
    var u;
    try { u = new URL(withScheme); } catch (e) { return '地址格式不合法'; }
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return '只支持 http/https';
    if (u.username || u.password) return '不要带用户名或口令';
    if ((u.pathname && u.pathname !== '/') || u.search || u.hash) return '只接受 origin，不要带路径、查询串或 #';
    return '';
  }

  function targetHost(value) {
    var raw = String(value || '').trim();
    if (!raw) return '';
    var withScheme = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(raw) ? raw : 'http://' + raw;
    try {
      var u = new URL(withScheme);
      return (u.hostname || '').toLowerCase().replace(/^\[|\]$/g, '');
    } catch (e) {
      return '';
    }
  }

  function isLoopbackHost(host) {
    return host === 'localhost' || /\.localhost$/.test(host) || host === '::1' || /^127\./.test(host);
  }

  function loopbackURLFor(value) {
    var raw = String(value || '').trim();
    if (!raw) return '';
    var withScheme = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(raw) ? raw : 'http://' + raw;
    try {
      var u = new URL(withScheme);
      return u.protocol + '//127.0.0.1' + (u.port ? ':' + u.port : '');
    } catch (e) {
      return '';
    }
  }

  function isLocalTargetHost(host) {
    var ips = (state.network && state.network.local_ips) || [];
    return ips.indexOf(host) >= 0;
  }

  function renderTargetLocalNote() {
    var box = $('targetLocalNote');
    if (!box) return;
    var host = targetHost($('target_url').value);
    if (!host || isLoopbackHost(host) || !isLocalTargetHost(host)) {
      box.style.display = 'none';
      box.textContent = '';
      return;
    }
    box.style.display = '';
    box.textContent = '这是 NAS 自己的 LAN 地址。反向代理会从 NAS 本机拨这个地址，可能超时；建议改用 127.0.0.1 并勾选“允许本机目标”。';
  }

  function onTargetInput() {
    $('targetError').textContent = '';
    var host = targetHost($('target_url').value);
    if (isLoopbackHost(host)) $('allow_loopback').checked = true;
    renderTargetLocalNote();
  }

  // Quick-fill preserves the scheme and port already in the field.
  function applyQuickHost(host) {
    var raw = $('target_url').value.trim();
    var scheme = 'http:';
    var port = '';
    try {
      var u = new URL(/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(raw) ? raw : 'http://' + (raw || ''));
      scheme = u.protocol;
      port = u.port;
    } catch (e) {}
    $('target_url').value = scheme + '//' + host + (port ? ':' + port : '');
    onTargetInput();
    $('target_url').focus();
  }

  function testTarget() {
    var err = targetError();
    $('targetError').textContent = err;
    if (err) return;
    var box = $('testResult');
    box.innerHTML = '<div class="alert info"><span class="spin"></span> 正在测试…</div>';
    api('/api/test-target', {
      method: 'POST',
      body: {
        target_url: $('target_url').value.trim(),
        mode: state.mode,
        dns_server: $('dns_server').value.trim(),
        allow_loopback: $('allow_loopback').checked
      }
    }).then(function (r) {
      if (r.reachable && r.needs_https) {
        var httpsTarget = r.https_target || '';
        box.innerHTML = '<div class="alert warn">TCP 可达，但目标在 HTTP 上要求改用 HTTPS' +
          (httpsTarget ? '（跳转到 <span class="mono">' + esc(httpsTarget) + '</span>）' : '') +
          '。如果继续用 ' + esc($('target_url').value.trim()) + '，浏览器会被目标带走、绕过代理。' +
          '<div class="detail">改用后如果打不开，请勾选“跳过 HTTPS 证书校验”（自签证书）。</div>' +
          (httpsTarget ? '<div style="margin-top:8px"><button class="btn sm" id="useHTTPSBtn" type="button">改用 ' + esc(httpsTarget) + '</button></div>' : '') +
          '</div>';
        var useHTTPS = $('useHTTPSBtn');
        if (useHTTPS) {
          useHTTPS.addEventListener('click', function () {
            $('target_url').value = httpsTarget;
            onTargetInput();
            testTarget();
          });
        }
      } else if (r.reachable) {
        box.innerHTML = '<div class="alert ok">TCP 可达，耗时 ' + r.elapsed_ms + ' ms。保存时仍会再做一次目标检查。</div>' +
          (r.local_target ? '<div class="detail">这是 NAS 的 LAN 地址；如果之后打不开，可以改用 127.0.0.1。</div>' : '');
      } else {
        var head = r.suggested_target
          ? '这个本机 LAN 地址从 NAS 自己拨不通，但回环地址可达。'
          : '不可达：' + targetErrorText(r);
        box.innerHTML = '<div class="alert err">' + head + '（' + r.elapsed_ms + ' ms）。这不阻止保存，但生成后可能打不开。' +
          (r.detail ? '<div class="detail">' + esc(r.detail) + '</div>' : '') +
          (r.suggested_target ? '<div style="margin-top:8px"><button class="btn sm" id="useLoopbackBtn" type="button">改用 ' + esc(r.suggested_target) + '</button></div>' : '') +
          '</div>';
        var use = $('useLoopbackBtn');
        if (use) {
          use.addEventListener('click', function () {
            $('target_url').value = r.suggested_target;
            $('allow_loopback').checked = true;
            renderTargetLocalNote();
            testTarget();
          });
        }
      }
    }).catch(function (e) {
      box.innerHTML = '<div class="alert err">测试失败：' + esc(msgOf(e)) + '</div>';
    });
  }

  var TARGET_ERROR_TEXT = {
    dns_timeout: 'DNS 解析超时（NAS 自己的域名解析没通，和端口无关）',
    dns_failure: 'DNS 解析失败',
    connect_failed: 'TCP 连接失败（端口不通或被防火墙拦）',
    loopback: '目标被拦截（回环地址，需勾选“允许本机目标”）',
    unspecified: '目标被拦截（未指定地址）',
    linklocal: '目标被拦截（链路本地地址）',
    multicast: '目标被拦截（多播地址）',
    reserved: '目标被拦截（保留地址）',
    port: '目标被拦截（端口在禁止范围内）',
    invalid: '目标地址不合法'
  };

  function targetErrorText(r) {
    return TARGET_ERROR_TEXT[r.error] || r.error || 'unknown';
  }

  function validAppName(s) {
    return s.length >= 3 && s.length <= 32 && /^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(s);
  }

  function pathError() {
    var p = $('path').value.trim();
    if (!p) return '';
    var parts = p.split('?');
    if (parts.length > 2) return '路径最多带一个 ? 查询';
    var pp = parts[0], query = parts.length > 1 ? parts[1] : '';
    if (!pp) return '路径必须以 / 开头';
    if (pp !== '/') {
      if (pp.charAt(0) !== '/') return '路径必须以 / 开头';
      if (pp.length > 128) return '路径最多 128 字节';
      if (pp.indexOf('//') >= 0 || pp.indexOf('/./') >= 0 || pp.indexOf('/../') >= 0) return '路径不能包含 //、/./ 或 /../';
      if (/[#\s]/.test(pp)) return '路径不能带 # 或空格';
      if (!/^\/[A-Za-z0-9._~!$&'()*+,;=:@%\/-]*$/.test(pp)) return '路径只能包含 URL 路径字符';
    }
    if (query.length > 256) return '查询参数最多 256 字节';
    if (/[#\s]/.test(query)) return '查询参数不能带 # 或空格';
    if (query && !/^[A-Za-z0-9._~!$&'()*+,;=:@\/?%-]+$/.test(query)) return '查询参数只能包含 URL query 字符';
    return '';
  }

  function checkName() {
    var name = $('appname').value.trim();
    var box = $('appnameMsg');
    if (!validAppName(name)) {
      box.className = 'error';
      box.textContent = '3–32 位，字母或数字开头，可用 . _ -。';
      return Promise.resolve(false);
    }
    if (state.editId && name === state.originalAppname) {
      box.className = 'help';
      box.textContent = '当前应用标识，首次安装后不可更改。';
      return Promise.resolve(true);
    }
    box.className = 'help';
    box.textContent = '检查中…';
    return api('/api/appnames/check?appname=' + encodeURIComponent(name)).then(function (r) {
      if (r.ok) {
        box.className = 'help';
        box.textContent = '可用。';
        return true;
      }
      box.className = 'error';
      box.textContent = r.reason || '不可用';
      return false;
    }).catch(function (e) {
      box.className = 'help';
      box.textContent = '无法确认：' + msgOf(e);
      return true;
    });
  }

  function collectInput() {
    var input = {
      appname: $('appname').value.trim(),
      display_name: $('display_name').value.trim(),
      description: $('description').value.trim(),
      version: $('version').value.trim(),
      target_url: $('target_url').value.trim(),
      mode: state.mode,
      entry_title: $('entry_title').value.trim(),
      path: $('path').value.trim(),
      ui_type: $('ui_type').value,
      all_users: $('all_users').checked,
      no_display: $('no_display').checked,
      file_types: [],
      install_volume: $('install_volume').value,
      skip_tls_verify: $('skip_tls_verify').checked,
      allow_loopback: $('allow_loopback').checked,
      lan_direct: $('lan_direct') ? $('lan_direct').checked : false,
      dns_server: $('dns_server').value.trim()
    };
    if (state.mode === 'reverse' && $('auth_on').checked) {
      input.basic_auth = { username: $('auth_user').value.trim(), password: $('auth_pass').value };
    }
    if (state.iconData) input.icon_data = state.iconData;
    if (state.iconRemove) input.remove_icon = true;
    return input;
  }

  function renderSummary() {
    var d = collectInput();
    var dl = $('summary');
    var rows = [
      ['目标', d.target_url],
      ['模式', d.mode === 'direct' ? '直连 302' : '反向代理'],
      ['局域网直连', d.mode === 'direct' ? '不适用' : (d.lan_direct ? '开启' : '关闭')],
      ['显示名称', d.display_name],
      ['appname', d.appname],
      ['入口路径', d.path || '/'],
      ['入口', fnConnectHost() ? (d.appname ? entryURL(d.appname, state.editPort, d.path) : '生成时按 appname 生成应用子域') : (state.editPort ? entryURL(d.appname, state.editPort, d.path) : '生成时自动分配端口')],
      ['安装卷', '卷 ' + d.install_volume],
      ['图标', state.iconNasPath ? 'NAS 文件（待保存）' : (state.iconURL ? '网络地址（待保存）' : (state.iconFetched ? '从目标站点抓取（待保存）' : (state.iconLibrary ? '从图标库获取（待保存）' : (state.iconData ? '自定义上传（待保存）' : (state.iconRemove ? '恢复默认' : (state.editHasIcon ? '当前为自定义' : '默认'))))))],
      ['DNS 服务器', d.dns_server || '系统默认'],
      ['Basic Auth', d.basic_auth ? ('开启 · ' + d.basic_auth.username) : '关闭'],
      ['跳过证书校验', d.skip_tls_verify ? '是' : '否'],
      ['允许本机目标', d.allow_loopback ? '是' : '否'],
      ['桌面可见', d.all_users ? '所有用户' : '仅管理员']
    ];
    dl.innerHTML = rows.map(function (r) {
      return '<dt>' + esc(r[0]) + '</dt><dd>' + esc(r[1]) + '</dd>';
    }).join('');
  }

  function validateStep(n) {
    if (n === 1) {
      var e = targetError();
      $('targetError').textContent = e;
      return !e;
    }
    if (n === 2) {
      var ok = true;
      var dn = $('display_name').value.trim();
      if (!dn || dn.length > 32) {
        $('displayError').textContent = '显示名称需要 1–32 个字符';
        ok = false;
      } else $('displayError').textContent = '';
      var an = $('appname').value.trim();
      if (!validAppName(an)) {
        $('appnameMsg').className = 'error';
        $('appnameMsg').textContent = '3–32 位，字母或数字开头，可用 . _ -。';
        ok = false;
      }
      var desc = $('description').value.trim();
      if (desc.length > 120) {
        $('descError').textContent = '描述最多 120 个字符';
        ok = false;
      } else $('descError').textContent = '';
      if (!ok) return false;
      return checkName();
    }
    if (n === 3) {
      var pe = pathError();
      $('pathError').textContent = pe;
      return !pe;
    }
    return true;
  }

  function next() {
    var n = state.step;
    if (n === 4) {
      submit();
      return;
    }
    if (!validateStep(n)) return;
    if (n === 1 && !$('description').value.trim()) {
      $('description').value = '通过代理访问 ' + $('target_url').value.trim();
    }
    if (n === 2) suggestAppNameIfNeeded();
    showStep(n + 1);
  }

  function suggestAppNameIfNeeded() {
    if (!$('appname').value) suggestAppName();
  }

  function submit() {
    var input = collectInput();
    if (!validAppName(input.appname)) { showStep(2); return; }
    $('nextBtn').disabled = true;
    var req = state.editId
      ? api('/api/targets/' + state.editId, { method: 'PUT', body: input })
      : api('/api/targets', { method: 'POST', body: input });
    req.then(function (t) {
      state.editId = t.spec.id;
      state.editPort = t.spec.port || 0;
      state.lastOpAppName = t.spec.appname;
      state.lastOpPort = t.spec.port || 0;
      if (t.spec && t.spec.target_url) $('target_url').value = t.spec.target_url;
      if (t.notice) toast(t.notice);
      return api('/api/targets/' + t.spec.id + '/apply', { method: 'POST', body: { kind: '' } });
    }).then(function (r) {
      $('applyBox').style.display = '';
      showProgress(r.operation_id);
    }).catch(function (e) {
      $('nextBtn').disabled = false;
      $('applyBox').style.display = '';
      $('applyAlert').innerHTML = '<div class="alert err">' + esc(msgOf(e)) + '</div>';
    });
  }

  function stepIndex(step) {
    return { 'validate': 0, 'build': 1, 'install': 2, 'start': 3, 'done': 4 }[step] || 0;
  }

  function renderProgress(op, failed) {
    var steps = document.querySelectorAll('#progressSteps .pstep');
    var cur = stepIndex(op.step);
    for (var i = 0; i < steps.length; i++) {
      steps[i].className = 'pstep';
      if (failed && i === cur) steps[i].className += ' fail';
      else if (i < cur || (op.status === 'succeeded' && i <= cur)) steps[i].className += ' done';
      else if (i === cur && op.status === 'running') steps[i].className += ' active';
    }
  }

  function showProgress(opId) {
    if (state.polling) clearInterval(state.polling);
    $('applyBox').style.display = '';
    $('applyAlert').innerHTML = '<div class="alert info"><span class="spin"></span> 正在执行，请保持页面打开…</div>';
    $('applyLinks').innerHTML = '';
    var tick = function () {
      api('/api/operations/' + encodeURIComponent(opId)).then(function (op) {
        renderProgress(op, op.status === 'failed');
        if (op.status === 'running') return;
        clearInterval(state.polling);
        state.polling = null;
        $('nextBtn').disabled = false;
        if (op.status === 'succeeded') {
          $('applyAlert').innerHTML = '<div class="alert ok">安装完成，应用已进入运行状态。</div>';
          toast('安装完成，应用已进入运行状态');
          switchTab('list');
          loadListCached();
        } else {
          $('applyAlert').innerHTML = '<div class="alert err">操作失败：' + esc(op.error || '未知错误') + '</div>' +
            '<div style="margin-top:10px"><a class="btn sm" href="' + apiURL('/api/targets/' + encodeURIComponent(state.editId) + '/package') + '">下载 fpk</a> <button class="btn sm" type="button" id="retryApply">重试安装</button></div>';
          var r = $('retryApply');
          if (r) r.addEventListener('click', function () { applyTarget(state.editId, 'reinstall'); });
          loadListCached();
        }
      }).catch(function (e) {
        clearInterval(state.polling);
        state.polling = null;
        $('applyAlert').innerHTML = '<div class="alert err">查询进度失败：' + esc(msgOf(e)) + '</div>';
        $('nextBtn').disabled = false;
      });
    };
    tick();
    state.polling = setInterval(tick, 1200);
  }

  function openSettings() {
    api('/api/settings').then(function (s) {
      state.settings.appname_prefix = s.appname_prefix || '';
      state.settings.appname_suffix = s.appname_suffix || '';
      state.settings.dns_server = s.dns_server || '';
      var prefix = esc(state.settings.appname_prefix);
      var suffix = esc(state.settings.appname_suffix);
      var dnsServer = esc(state.settings.dns_server);
      openModal('全局设置',
        '<p class="lede" style="margin-top:0">应用标识的公共前缀与后缀，只影响新建时的自动建议，不会改动已创建的应用。</p>' +
        '<div class="grid-2">' +
        '<div class="field"><label for="setPrefix">前缀</label><input id="setPrefix" class="input mono" maxlength="16" value="' + prefix + '" placeholder="proxy."><div class="help">最多 16 字节，只允许字母、数字、. _ -；非空时必须以字母或数字开头。</div></div>' +
        '<div class="field"><label for="setSuffix">后缀</label><input id="setSuffix" class="input mono" maxlength="16" value="' + suffix + '" placeholder=".prod"><div class="help">最多 16 字节；前后缀合计不超过 24 字节。</div></div>' +
        '</div>' +
        '<div class="field"><label>预览</label><div id="affixPreview" class="mono faint"></div></div>' +
        '<div class="field"><label for="setDNS">默认 DNS 服务器</label><input id="setDNS" class="input mono" value="' + dnsServer + '" placeholder="留空用系统 DNS，例如 223.5.5.5"><div class="help">新建应用时预填到“入口与高级”；只影响之后新建或重新保存的应用，已装应用保持原值。</div></div>' +
        '<div id="settingsError" class="error"></div>',
        [
          { label: '取消' },
          { label: '保存', cls: 'primary', onClick: function (close) { saveSettings(close); } }
        ]);
      ['setPrefix', 'setSuffix'].forEach(function (id) {
        var el = $(id);
        if (el) el.addEventListener('input', updateAffixPreview);
      });
      updateAffixPreview();
    }).catch(function (err) { toast(msgOf(err), true); });
  }

  function settingsInput() {
    return {
      appname_prefix: $('setPrefix') ? $('setPrefix').value : '',
      appname_suffix: $('setSuffix') ? $('setSuffix').value : '',
      dns_server: $('setDNS') ? $('setDNS').value.trim() : ''
    };
  }

  function updateAffixPreview() {
    if (!$('affixPreview')) return;
    var s = settingsInput();
    var sample = (s.appname_prefix || '') + 'home' + (s.appname_suffix || '') + '.9f3a';
    $('affixPreview').textContent = sample;
    if ($('settingsError')) $('settingsError').textContent = '';
  }

  function saveSettings(close) {
    var s = settingsInput();
    api('/api/settings', { method: 'PUT', body: s }).then(function (out) {
      state.settings.appname_prefix = out.appname_prefix || '';
      state.settings.appname_suffix = out.appname_suffix || '';
      state.settings.dns_server = out.dns_server || '';
      if (!state.editId && !$('dns_server').value) $('dns_server').value = state.settings.dns_server || '';
      if (!state.editId && !state.appnameTouched && $('display_name').value.trim()) suggestAppName();
      toast('设置已保存');
      close();
    }).catch(function (err) {
      if ($('settingsError')) $('settingsError').textContent = msgOf(err);
      else toast(msgOf(err), true);
    });
  }

  function init() {
    try {
      var savedSort = JSON.parse(localStorage.getItem('daili.sort') || 'null');
      if (savedSort && (savedSort.key === 'name' || savedSort.key === 'created' || savedSort.key === 'updated')) {
        state.sortKey = savedSort.key;
        state.sortReverse = !!savedSort.reverse;
      }
    } catch (e) {}
    renderSortBar();
    loadHealth();
    loadSettings();
    loadNetwork();
    loadListCached();
    loadVolumes();

    $('settingsBtn').addEventListener('click', openSettings);
    $('newBtn').addEventListener('click', startNew);
    $('importBtn').addEventListener('click', openImport);
    if ($('exportBtn')) $('exportBtn').href = apiURL('/api/export');
    $('wizardBackBtn').addEventListener('click', function () {
      switchTab('list');
      loadListCached();
    });
    $('refreshBtn').addEventListener('click', function () {
      loadListCached();
      loadHealth();
      loadNetwork();
    });
    $('listBody').addEventListener('click', onListClick);
    $('listBody').addEventListener('change', onListChange);
    if ($('selectionBar')) $('selectionBar').addEventListener('click', onSelectionClick);
    if ($('listTabs')) $('listTabs').addEventListener('click', function (e) {
      var b = e.target.closest('.tab');
      if (b) switchListTab(b.getAttribute('data-ltab'));
    });
    if ($('sortGroup')) $('sortGroup').addEventListener('click', function (e) {
      var b = e.target.closest('[data-sort]');
      if (b) setSort(b.getAttribute('data-sort'), state.sortReverse);
    });
    if ($('sortReverse')) $('sortReverse').addEventListener('click', function () {
      setSort(state.sortKey, !state.sortReverse);
    });
    $('testBtn').addEventListener('click', testTarget);
    $('checkNameBtn').addEventListener('click', checkName);
    $('iconPick').addEventListener('click', function () { $('iconFile').click(); });
    $('iconFile').addEventListener('change', onIconPick);
    $('iconReset').addEventListener('click', onIconReset);
    $('iconFetch').addEventListener('click', onIconFetch);
    $('iconLibrary').addEventListener('click', onIconLibrary);
    $('iconNas').addEventListener('click', onIconNas);
    if ($('iconUrl')) $('iconUrl').addEventListener('click', onIconURL);
    if ($('iconMenu')) {
      $('iconMenu').addEventListener('click', function (e) {
        if (e.target.closest('button')) $('iconMenu').open = false;
      });
    }
    $('nextBtn').addEventListener('click', next);
    // The rail lets you jump back to an earlier step (for example to change the
    // target of an existing app); forward navigation always re-validates.
    $('stepRail').addEventListener('click', function (e) {
      var el = e.target.closest('.step');
      if (!el || state.polling) return;
      var n = Number(el.getAttribute('data-step'));
      if (!n || n >= state.step || n > (state.maxStep || 1)) return;
      showStep(n);
    });
    $('backBtn').addEventListener('click', function () { if (state.step > 1) showStep(state.step - 1); });
    $('cancelBtn').addEventListener('click', function () {
      switchTab('list');
      if (state.polling) { clearInterval(state.polling); state.polling = null; }
    });

    $('display_name').addEventListener('input', function () {
      if (!state.appnameTouched) suggestAppName();
      $('displayError').textContent = '';
    });
    $('appname').addEventListener('input', function () {
      state.appnameTouched = true;
      $('appnameMsg').className = 'help';
      $('appnameMsg').textContent = '3–32 位，字母或数字开头，可用 . _ -。';
    });
    $('target_url').addEventListener('input', onTargetInput);
    if ($('path')) $('path').addEventListener('input', function () { $('pathError').textContent = ''; });
    if ($('quickLocalhost')) $('quickLocalhost').addEventListener('click', function () { applyQuickHost('localhost'); });
    if ($('quickLoopback')) $('quickLoopback').addEventListener('click', function () { applyQuickHost('127.0.0.1'); });
    document.querySelectorAll('.mode-card').forEach(function (b) {
      b.addEventListener('click', function () { setMode(b.getAttribute('data-mode')); });
    });
    $('auth_on').addEventListener('change', function () {
      $('authFields').style.display = $('auth_on').checked ? '' : 'none';
    });

    document.addEventListener('click', function (e) {
      if (!document.getElementById('actionMenu')) return;
      if (e.target.closest('#actionMenu') || e.target.closest('button[data-act="more"]')) return;
      closeActionMenu();
    });
    document.addEventListener('keydown', function (e) {
      if (e.key === 'Escape') closeActionMenu();
    });
    window.addEventListener('resize', closeActionMenu);
    window.addEventListener('scroll', function (e) {
      if (e.target === document || e.target === window) closeActionMenu();
    }, true);
  }

  document.addEventListener('DOMContentLoaded', init);
})();