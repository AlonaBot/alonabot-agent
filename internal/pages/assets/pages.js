// Agent 页面只通过套件桥读取数据，所有用户内容均作为文本节点呈现。
'use strict';
(() => {
  const page = document.documentElement.dataset.page;
  const app = document.querySelector('#app');
  const dialog = document.querySelector('#dialog');
  const api = window.AlonaBot;
  const keys = [
    'search', 'refresh', 'empty', 'loading', 'new_persona', 'edit', 'delete', 'cancel', 'save',
    'name', 'prompt', 'references', 'sessions', 'reconnect', 'tools', 'skill_hint',
    'problems', 'memory', 'user', 'conversations', 'view', 'scope', 'instance', 'entries',
    'add_entry', 'confirm_delete', 'creator', 'target', 'trigger', 'next_at',
    'created_at', 'close', 'disconnected', 'connected', 'error', 'images', 'role',
    'previous_page', 'next_page', 'expand', 'collapse', 'more_entries', 'confirm_remove',
    'kind', 'speaker', 'compaction', 'covered_through', 'compression_truncate', 'compression_summary',
    'add_mcp', 'import_clipboard', 'manual_config', 'clipboard_import', 'transport', 'transport_stdio_desc', 'transport_http_desc', 'transport_sse_desc', 'command',
    'args', 'args_hint', 'url', 'env', 'headers', 'add_pair', 'key_placeholder',
    'value_placeholder', 'secret_keep_placeholder', 'read_clipboard', 'clipboard_placeholder',
    'clipboard_unsupported', 'clipboard_empty', 'parse_invalid', 'detected_servers',
    'fill_manual', 'import_now', 'config_source', 'new_skill', 'upload_skill', 'description',
    'skill_body', 'skill_name_hint', 'skill_body_placeholder', 'archive_file',
    'archive_drop_hint', 'overwrite_existing', 'uploading', 'upload_btn', 'external_source',
    'actions', 'clear', 'confirm_clear_conversation', 'mcp_hint',
    'managed_source', 'skill_source', 'new_memory', 'new_user_profile', 'scope_memory_hint',
    'scope_user_hint', 'instance_hint', 'new_task', 'edit_task', 'chat_sid', 'chat_sid_hint',
    'task_telegram_type_unconfirmed', 'task_target_invalid', 'chat_id', 'thread_id',
    'trigger_type', 'trigger_cron', 'trigger_interval', 'trigger_at', 'timezone', 'task_prompt',
    'tool_calls', 'tool_status_ok', 'tool_status_error', 'tool_status_denied',
    'tool_original_name', 'tool_args', 'tool_result', 'tool_empty_value',
    'effect_unspecified', 'effect_read', 'effect_write', 'effect_destructive', 'every', 'no_match', 'empty_personas', 'empty_personas_hint', 'empty_mcp', 'empty_skills',
    'empty_conversations', 'empty_conversations_hint', 'empty_memory', 'empty_memory_hint',
    'empty_user', 'empty_user_hint', 'empty_tasks', 'empty_tasks_hint',
  ];
  let words = {}, state, filter = '', currentPage = 1, section = 'conversations', targetFilter = '';
  let localeVersion = 0, loadFailure = null;
  const pageSize = 8;
  const text = key => words[key] || `pages.${key}`;

  function node(tag, value, className) {
    const element = document.createElement(tag);
    if (value !== undefined) element.textContent = value;
    if (className) element.className = className;
    return element;
  }
  function label(key) { const element = node('span', text(key)); element.dataset.i18n = key; return element; }
  function skeleton(rows) {
    const box = node('div', undefined, 'skeleton-list');
    box.setAttribute('role', 'status');
    box.setAttribute('aria-label', text('loading'));
    for (let index = 0; index < rows; index++) box.append(node('span', undefined, 'skeleton'));
    return box;
  }
  function icon(name) {
    const namespace = 'http://www.w3.org/2000/svg', svg = document.createElementNS(namespace, 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    svg.setAttribute('class', 'icon');
    svg.setAttribute('aria-hidden', 'true');
    for (const [tag, attributes] of window.pageIcons[name]) {
      const shape = document.createElementNS(namespace, tag);
      for (const [key, value] of Object.entries(attributes)) shape.setAttribute(key, value);
      svg.append(shape);
    }
    return svg;
  }
  function button(key, action, className, iconName) {
    const element = node('button', undefined, className);
    element.type = 'button';
    if (iconName) element.append(icon(iconName));
    element.append(label(key));
    element.addEventListener('click', action);
    return element;
  }
  function iconButton(key, iconName, action, className = '') {
    const element = node('button', undefined, `icon-button ${className}`);
    element.type = 'button';
    element.title = text(key);
    element.setAttribute('aria-label', text(key));
    element.append(icon(iconName));
    element.addEventListener('click', action);
    return element;
  }
  function emptyState(iconName, title, hint) {
    const box = node('div', undefined, 'empty'), tile = node('span', undefined, 'icon-tile');
    tile.append(icon(iconName));
    box.append(tile, node('strong', title));
    if (hint) box.append(node('p', hint, 'muted'));
    return box;
  }
  function errorAt(region, error) {
    const references = error.references?.map(ref => `${ref.name} (${ref.sessions})`).join(', ');
    region.textContent = [error.message, error.code, references].filter(Boolean).join(' · ');
    region.hidden = false;
  }
  async function request(method, path, body) {
    const response = await api.request(method, `/pages/api/${path}`, body);
    if (!response.ok || response.status < 200 || response.status >= 300) {
      const error = new Error(response.data?.description || response.body || `HTTP ${response.status}`);
      error.code = response.data?.code;
      error.references = response.data?.references;
      error.cleanupError = response.data?.cleanup_error;
      throw error;
    }
    return response.data;
  }
  function errorRegion() {
    const region = node('p', undefined, 'error');
    region.setAttribute('role', 'alert');
    region.hidden = true;
    return region;
  }
  async function readPage() {
    if (page !== 'memory') return request('GET', page);
    const [conversations, memory] = await Promise.all([request('GET', 'conversation'), request('GET', 'memory')]);
    return { ...conversations, ...memory };
  }
  async function load(read = readPage) {
    const previousError = document.querySelector('#page-error');
    if (previousError) previousError.hidden = true;
    app.setAttribute('aria-busy', 'true');
    try {
      state = await read();
      renderList();
    } catch (failure) {
      // 重新读取已生效、只有旧连接清理失败时，仍要取回最新列表。
      if (failure.cleanupError && read !== readPage) await load();
      // 翻译完成或切换标签会重建提示区，请求结束时再取当前节点。
      const error = document.querySelector('#page-error');
      if (error) errorAt(error, failure);
      else loadFailure = failure;
    } finally {
      app.setAttribute('aria-busy', 'false');
    }
  }
  // MCP 和技能可以直接改文件，刷新时一并重新读取文件。
  function refresh() {
    return page === 'mcp' || page === 'skills' ? load(() => request('POST', `${page}/reload`, {})) : load();
  }

  // 页码与 WebUI 的分页一致：首页、末页、当前页前后各一页，其余省略。
  function pager(current, pages, go) {
    const nav = node('nav', undefined, 'page-numbers');
    const step = (key, name, target) => {
      const control = iconButton(key, name, () => go(target));
      control.disabled = target < 1 || target > pages;
      return control;
    };
    nav.append(step('previous_page', 'chevron-left', current - 1));
    let previous = 0;
    for (let number = 1; number <= pages; number++) {
      if (number !== 1 && number !== pages && Math.abs(number - current) > 1) continue;
      if (number - previous > 1) nav.append(node('span', '…', 'muted'));
      const control = node('button', String(number)); control.type = 'button';
      if (number === current) { control.setAttribute('aria-current', 'page'); control.disabled = true; }
      control.addEventListener('click', () => go(number));
      nav.append(control);
      previous = number;
    }
    nav.append(step('next_page', 'chevron-right', current + 1));
    return nav;
  }
  // 弹窗里的长列表：可搜索、分页，超出行数的正文收起。renderRow 返回带 .row-actions 的一行，.clamp 是可收起的正文。
  // fromEnd 从末尾开始分页，不满一页的部分留在第一页。
  function pagedList(items, size, renderRow, iconName, { action, fromEnd = false } = {}) {
    const element = node('div', undefined, 'paged'), list = node('div', undefined, 'paged-list'), footer = node('div', undefined, 'paged-footer');
    const bar = node('div', undefined, 'paged-bar'), search = node('input'), searchBox = node('div', undefined, 'search');
    let current = 1;
    const draw = (target = current) => {
      const query = search.value.toLocaleLowerCase();
      const matches = items.filter(item => JSON.stringify(item).toLocaleLowerCase().includes(query));
      const pages = Math.max(1, Math.ceil(matches.length / size));
      current = Math.min(target, pages);
      searchBox.hidden = !query && items.length <= size;
      bar.hidden = searchBox.hidden && !action;
      dialog.classList.toggle('dialog-tall', items.length > size);
      const end = fromEnd ? matches.length - (pages - current) * size : current * size;
      list.replaceChildren(...matches.slice(Math.max(0, end - size), end).map(renderRow));
      if (!matches.length) list.append(emptyState(items.length ? 'search' : iconName, text(items.length ? 'no_match' : 'empty')));
      footer.replaceChildren(...(pages > 1 ? [pager(current, pages, go)] : []));
      for (const body of list.querySelectorAll('.clamp')) {
        if (body.scrollHeight <= body.clientHeight + 1) continue;
        const toggle = iconButton('expand', 'chevron-down', () => {
          const open = body.classList.toggle('open'), key = open ? 'collapse' : 'expand';
          toggle.setAttribute('aria-expanded', String(open));
          toggle.setAttribute('aria-label', text(key)); toggle.title = text(key);
        }, 'expand');
        toggle.setAttribute('aria-expanded', 'false');
        body.closest('.paged-row').querySelector('.row-actions').append(toggle);
      }
    };
    const go = target => { draw(target); list.scrollTop = 0; };
    search.type = 'search'; search.placeholder = text('search'); search.setAttribute('aria-label', text('search'));
    search.addEventListener('input', () => go(1));
    // 在搜索框按回车不提交弹窗表单。
    search.addEventListener('keydown', event => { if (event.key === 'Enter') event.preventDefault(); });
    searchBox.append(icon('search'), search);
    bar.append(searchBox);
    if (action) bar.append(action);
    element.append(bar, list);
    return { element, footer, draw };
  }
  // 需要翻页时弹窗高度固定，翻页和展开不会跳动；页码与关闭按钮同一行。
  function openBrowser(title, content, footer) {
    openDialog(title, content);
    dialog.classList.add('dialog-browse');
    dialog.querySelector('.dialog-actions').prepend(footer);
  }
  function openDialog(title, content, save, submitKey = 'save', submitClass = 'ab-btn-primary') {
    dialog.className = '';
    dialog.replaceChildren();
    const heading = node('h2');
    if (typeof title === 'string') heading.textContent = title; else heading.append(title);
    heading.id = 'dialog-title';
    dialog.append(heading);
    const form = node('form'), error = errorRegion(), actions = node('div', undefined, 'dialog-actions');
    form.append(content, error);
    actions.append(button(save ? 'cancel' : 'close', () => dialog.close()));
    if (save) {
      const submit = button(submitKey, () => {});
      submit.type = 'submit';
      if (submitClass) submit.classList.add(submitClass);
      actions.append(submit);
      form.addEventListener('submit', async event => {
        event.preventDefault();
        submit.disabled = true;
        error.hidden = true;
        try {
          await save();
          dialog.close();
          await load();
        } catch (failure) {
          if (failure?.cleanupError) {
            dialog.close();
            await load();
            const pageErrorEl = document.querySelector('#page-error');
            if (pageErrorEl) errorAt(pageErrorEl, failure);
            return;
          }
          errorAt(error, failure);
        } finally {
          submit.disabled = false;
        }
      });
    }
    form.append(actions);
    dialog.append(form);
    dialog.showModal();
  }
  function field(key, control, hintKey) {
    const row = node('label', undefined, 'field');
    row.append(label(key), control);
    if (hintKey) row.append(node('span', text(hintKey), 'muted secondary'));
    return row;
  }

  // ---- MCP 剪贴板与 JSON 自动识别解析器 ----
  function normalizePairs(raw) {
    if (!raw) return [];
    if (Array.isArray(raw)) {
      return raw
        .filter(item => item && typeof item.name === 'string' && item.name.trim())
        .map(item => ({ name: item.name.trim(), value: String(item.value ?? '') }));
    }
    if (typeof raw === 'object') {
      return Object.entries(raw)
        .filter(([k]) => String(k).trim() !== '')
        .map(([k, v]) => ({ name: String(k).trim(), value: String(v ?? '') }));
    }
    return [];
  }

  function deriveNameFromEntry(entry, fallbackIndex) {
    if (typeof entry.name === 'string' && entry.name.trim()) return entry.name.trim();
    const rawUrl = entry.url || entry.serverUrl || entry.httpUrl;
    if (typeof rawUrl === 'string' && rawUrl.trim()) {
      try {
        const host = new URL(rawUrl.trim()).hostname.replace(/[^a-zA-Z0-9_-]/g, '-');
        if (host) return host;
      } catch {
        // fallback below
      }
    }
    if (typeof entry.command === 'string' && entry.command.trim()) {
      const base = entry.command.trim().split(/[\\/]/).pop().replace(/[^a-zA-Z0-9_-]/g, '-');
      if (base) return base;
    }
    return `mcp-server-${fallbackIndex + 1}`;
  }

  function normalizeOneMCP(rawName, entry, index) {
    if (!entry || typeof entry !== 'object') return null;
    const rawUrl = String(entry.url || entry.serverUrl || entry.httpUrl || '').trim();
    const rawCommand = String(entry.command || '').trim();
    const rawType = String(entry.transport || entry.type || '').trim().toLowerCase();
    let transport = '';
    if (rawType === 'stdio' || (!rawUrl && rawCommand)) {
      transport = 'stdio';
    } else if (rawType === 'sse') {
      transport = 'sse';
    } else if (
      rawType === 'streamable-http' ||
      rawType === 'streamablehttp' ||
      rawType === 'http' ||
      rawUrl
    ) {
      transport = 'streamable-http';
    }
    if (!transport) return null;
    const name = rawName ? String(rawName).trim() : deriveNameFromEntry(entry, index);
    if (transport === 'stdio') {
      if (!rawCommand) return null;
      const args = Array.isArray(entry.args) ? entry.args.map(item => String(item)) : [];
      return { name, transport, command: rawCommand, args, env: normalizePairs(entry.env) };
    }
    if (!rawUrl) return null;
    return { name, transport, url: rawUrl, headers: normalizePairs(entry.headers) };
  }

  function parseMCPClipboard(rawText) {
    const trimmed = rawText.trim();
    if (!trimmed) return { servers: [], error: '' };
    let data;
    try {
      data = JSON.parse(trimmed);
    } catch {
      return { servers: [], error: text('parse_invalid') };
    }
    const list = [];
    const mapContainer = data && typeof data === 'object' ? (data.mcpServers || data.servers) : null;
    if (mapContainer && typeof mapContainer === 'object' && !Array.isArray(mapContainer)) {
      let idx = 0;
      for (const [key, value] of Object.entries(mapContainer)) {
        const parsed = normalizeOneMCP(key, value, idx++);
        if (!parsed) return { servers: [], error: text('parse_invalid') };
        list.push(parsed);
      }
    } else if (Array.isArray(data)) {
      for (const [idx, item] of data.entries()) {
        const parsed = normalizeOneMCP('', item, idx);
        if (!parsed) return { servers: [], error: text('parse_invalid') };
        list.push(parsed);
      }
    } else if (data && typeof data === 'object') {
      const single = normalizeOneMCP('', data, 0);
      if (single) {
        list.push(single);
      } else {
        // 支持直接粘贴 {"serverName": {"command": ...}} 片段。
        let idx = 0;
        for (const [key, value] of Object.entries(data)) {
          const parsed = normalizeOneMCP(key, value, idx++);
          if (!parsed) return { servers: [], error: text('parse_invalid') };
          list.push(parsed);
        }
      }
    }
    if (!list.length) return { servers: [], error: text('parse_invalid') };
    return { servers: list, error: '' };
  }

  // ---- MCP 添加 / 编辑弹窗（手动配置 + 剪贴板导入双模式） ----
  function openMCPDialog(existingServer, initialMode = 'manual') {
    const isEdit = Boolean(existingServer);
    let activeMode = isEdit ? 'manual' : initialMode;
    let parsedClipboard = [];

    const container = node('div', undefined, 'mcp-dialog-body');
    const modeTabs = node('div', undefined, 'tabs');
    const manualPane = node('div');
    const importPane = node('div');

    // 手动配置表单控件
    const nameInput = node('input');
    nameInput.type = 'text';
    nameInput.required = true;
    nameInput.value = existingServer?.name || '';

    let selectedTransport = existingServer?.transport || 'stdio';
    const transportGroup = node('div', undefined, 'transport-grid');
    transportGroup.setAttribute('role', 'radiogroup');
    transportGroup.setAttribute('aria-label', text('transport'));
    const transportButtons = new Map();
    const transportOptions = [
      { value: 'stdio', title: 'stdio', descKey: 'transport_stdio_desc' },
      { value: 'streamable-http', title: 'streamable-http', descKey: 'transport_http_desc' },
      { value: 'sse', title: 'sse', descKey: 'transport_sse_desc' },
    ];

    const stdioSection = node('div');
    const commandInput = node('input');
    commandInput.type = 'text';
    commandInput.placeholder = 'npx';
    commandInput.value = existingServer?.command || '';

    const argsInput = node('textarea');
    argsInput.rows = 3;
    argsInput.className = 'mono';
    argsInput.value = (existingServer?.args || []).join('\n');

    const envList = node('div', undefined, 'pair-list');
    const envEditors = [];
    const addPairRow = (listEl, editors, keyName = '', value = '', keep = false) => {
      const row = node('div', undefined, 'pair-row');
      const k = node('input');
      k.type = 'text';
      k.placeholder = text('key_placeholder');
      k.value = keyName;
      k.className = 'mono';
      const v = node('input');
      v.type = 'password';
      v.placeholder = keep ? text('secret_keep_placeholder') : text('value_placeholder');
      v.value = value;
      v.className = 'mono';
      const item = { k, v, keep, removed: false };
      editors.push(item);
      const del = button('delete', () => { item.removed = true; row.remove(); });
      row.append(k, v, del);
      listEl.append(row);
    };
    (existingServer?.env_names || []).forEach(keyName => addPairRow(envList, envEditors, keyName, '', true));
    const envBlock = node('div', undefined, 'field');
    envBlock.append(label('env'), envList, button('add_pair', () => addPairRow(envList, envEditors)));
    stdioSection.append(field('command', commandInput), field('args', argsInput, 'args_hint'), envBlock);

    const httpSection = node('div');
    const urlInput = node('input');
    urlInput.type = 'url';
    urlInput.placeholder = 'https://mcp.example.com/mcp';
    urlInput.value = existingServer?.url || '';

    const headerList = node('div', undefined, 'pair-list');
    const headerEditors = [];
    (existingServer?.header_names || []).forEach(keyName => addPairRow(headerList, headerEditors, keyName, '', true));
    const headerBlock = node('div', undefined, 'field');
    headerBlock.append(label('headers'), headerList, button('add_pair', () => addPairRow(headerList, headerEditors)));
    httpSection.append(field('url', urlInput), headerBlock);

    const setTransport = next => {
      selectedTransport = next;
      const isStdio = next === 'stdio';
      stdioSection.hidden = !isStdio;
      httpSection.hidden = isStdio;
      for (const [val, btn] of transportButtons.entries()) {
        const active = val === next;
        btn.setAttribute('aria-checked', String(active));
        btn.classList.toggle('active', active);
      }
    };
    for (const opt of transportOptions) {
      const btn = node('button', undefined, 'transport-option');
      btn.type = 'button';
      btn.setAttribute('role', 'radio');
      const head = node('div', undefined, 'transport-option-head');
      head.append(node('span', undefined, 'transport-dot'), node('strong', opt.title, 'mono'));
      btn.append(head, node('span', text(opt.descKey), 'muted secondary'));
      btn.addEventListener('click', () => setTransport(opt.value));
      transportButtons.set(opt.value, btn);
      transportGroup.append(btn);
    }
    setTransport(selectedTransport);

    const transportField = node('div', undefined, 'field');
    transportField.append(label('transport'), transportGroup);
    manualPane.append(field('name', nameInput), transportField, stdioSection, httpSection);

    // 粘贴板 / JSON 识别导入面板
    const pasteBar = node('div', undefined, 'paste-bar');
    const pasteArea = node('textarea', undefined, 'mono');
    pasteArea.rows = 8;
    pasteArea.placeholder = text('clipboard_placeholder');
    const parseHint = node('p', undefined, 'error');
    parseHint.hidden = true;
    const previewList = node('div', undefined, 'import-preview');

    const fillManualFrom = server => {
      nameInput.value = server.name || '';
      setTransport(server.transport || 'stdio');
      commandInput.value = server.command || '';
      argsInput.value = (server.args || []).join('\n');
      urlInput.value = server.url || '';
      envList.replaceChildren();
      envEditors.length = 0;
      (server.env || []).forEach(pair => addPairRow(envList, envEditors, pair.name, pair.value, false));
      headerList.replaceChildren();
      headerEditors.length = 0;
      (server.headers || []).forEach(pair => addPairRow(headerList, headerEditors, pair.name, pair.value, false));
      switchMode('manual');
    };

    const runParse = () => {
      const res = parseMCPClipboard(pasteArea.value);
      parsedClipboard = res.servers;
      previewList.replaceChildren();
      if (res.error) {
        parseHint.textContent = res.error;
        parseHint.hidden = false;
        return;
      }
      parseHint.hidden = true;
      if (!parsedClipboard.length) return;
      previewList.append(node('p', `${text('detected_servers')}: ${parsedClipboard.length}`, 'muted secondary'));
      for (const item of parsedClipboard) {
        const cardEl = node('div', undefined, 'preview-item');
        const info = node('div');
        info.append(
          node('strong', item.name),
          node('span', item.transport, 'ab-badge'),
          node('div', item.transport === 'stdio' ? [item.command, ...(item.args || [])].join(' ') : item.url, 'muted mono secondary'),
        );
        cardEl.append(info);
        if (parsedClipboard.length === 1) {
          cardEl.append(button('fill_manual', () => fillManualFrom(item)));
        }
        previewList.append(cardEl);
      }
    };
    pasteArea.addEventListener('input', runParse);

    const readClip = async () => {
      parseHint.hidden = true;
      if (!navigator.clipboard || !navigator.clipboard.readText) {
        parseHint.textContent = text('clipboard_unsupported');
        parseHint.hidden = false;
        return;
      }
      try {
        const clip = await navigator.clipboard.readText();
        if (!clip.trim()) {
          parseHint.textContent = text('clipboard_empty');
          parseHint.hidden = false;
          return;
        }
        pasteArea.value = clip;
        runParse();
      } catch {
        parseHint.textContent = text('clipboard_unsupported');
        parseHint.hidden = false;
      }
    };
    pasteBar.append(button('read_clipboard', () => { void readClip(); }));
    importPane.append(pasteBar, field('clipboard_import', pasteArea), parseHint, previewList);

    const manualTab = button('manual_config', () => switchMode('manual'));
    const importTab = button('clipboard_import', () => switchMode('import'));
    const switchMode = next => {
      activeMode = next;
      manualPane.hidden = next !== 'manual';
      importPane.hidden = next !== 'import';
      if (next === 'manual') {
        manualTab.setAttribute('aria-current', 'page');
        importTab.removeAttribute('aria-current');
      } else {
        importTab.setAttribute('aria-current', 'page');
        manualTab.removeAttribute('aria-current');
      }
    };
    if (!isEdit) {
      modeTabs.append(manualTab, importTab);
      container.append(modeTabs);
    }
    container.append(manualPane, importPane);
    switchMode(activeMode);

    const collectPairs = editors => {
      const pairs = [];
      const keep = [];
      for (const item of editors) {
        if (item.removed) continue;
        const k = item.k.value.trim();
        if (!k) continue;
        if (item.keep && item.v.value === '') {
          keep.push(k);
        } else {
          pairs.push({ name: k, value: item.v.value });
        }
      }
      return { pairs, keep };
    };

    openDialog(label(isEdit ? 'edit' : 'add_mcp'), container, async () => {
      if (activeMode === 'import') {
        runParse();
        if (!parsedClipboard.length) {
          throw new Error(text('parse_invalid'));
        }
        return request('POST', 'mcp', { servers: parsedClipboard });
      }
      const transport = selectedTransport;
      const payload = { name: nameInput.value.trim(), transport };
      if (isEdit) payload.original_name = existingServer.name;
      if (transport === 'stdio') {
        payload.command = commandInput.value.trim();
        payload.args = argsInput.value.split('\n').map(line => line.trim()).filter(Boolean);
        const env = collectPairs(envEditors);
        payload.env = env.pairs;
        if (env.keep.length) payload.keep_env = env.keep;
      } else {
        payload.url = urlInput.value.trim();
        const hdr = collectPairs(headerEditors);
        payload.headers = hdr.pairs;
        if (hdr.keep.length) payload.keep_headers = hdr.keep;
      }
      return request(isEdit ? 'PUT' : 'POST', 'mcp', payload);
    });

    if (!isEdit && initialMode === 'import') {
      void readClip();
    }
  }

  // ---- 技能手动编辑与压缩包上传弹窗 ----
  function openSkillEditor(existingSkill, readOnly = false) {
    const isEdit = Boolean(existingSkill);
    const content = node('div');
    const nameInput = node('input', undefined, 'mono');
    nameInput.type = 'text';
    nameInput.required = true;
    nameInput.value = existingSkill?.name || '';
    nameInput.readOnly = readOnly;
    nameInput.placeholder = 'my-custom-skill';

    const descInput = node('input');
    descInput.type = 'text';
    descInput.required = true;
    descInput.value = existingSkill?.description || '';
    descInput.readOnly = readOnly;

    const bodyInput = node('textarea', undefined, 'mono');
    bodyInput.rows = 12;
    bodyInput.value = existingSkill?.body || '';
    bodyInput.readOnly = readOnly;
    bodyInput.placeholder = text('skill_body_placeholder');

    let sourceSelect = null;
    if (!isEdit && !readOnly && state?.external_dir) {
      sourceSelect = node('select');
      const managedOpt = node('option', text('managed_source'));
      managedOpt.value = 'managed';
      const extOpt = node('option', `${text('external_source')} (${state.external_dir})`);
      extOpt.value = 'external';
      sourceSelect.append(managedOpt, extOpt);
    }

    content.append(
      field('name', nameInput, readOnly ? undefined : 'skill_name_hint'),
      ...(sourceSelect ? [field('skill_source', sourceSelect)] : []),
      field('description', descInput),
      field('skill_body', bodyInput),
    );
    if (readOnly) {
      openDialog(existingSkill.name, content);
      return;
    }
    openDialog(label(isEdit ? 'edit' : 'new_skill'), content, () => {
      const payload = {
        name: nameInput.value.trim(),
        description: descInput.value.trim(),
        body: bodyInput.value,
      };
      if (isEdit) {
        payload.original_name = existingSkill.name;
        payload.source = existingSkill.source || (existingSkill.managed ? 'managed' : 'external');
        if (existingSkill.dir_name) payload.dir_name = existingSkill.dir_name;
      } else if (sourceSelect) {
        payload.source = sourceSelect.value;
      }
      return request(isEdit ? 'PUT' : 'POST', 'skills', payload);
    });
  }

  function fileToBase64(file) {
    return new Promise((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => {
        const result = String(reader.result || '');
        const comma = result.indexOf(',');
        resolve(comma >= 0 ? result.slice(comma + 1) : result);
      };
      reader.onerror = () => reject(new Error('Failed to read archive file'));
      reader.readAsDataURL(file);
    });
  }

  function openSkillUpload() {
    const content = node('div');
    let selectedFile = null;

    const drop = node('label', undefined, 'upload-drop');
    const fileInput = node('input');
    fileInput.type = 'file';
    fileInput.accept = '.zip,.tar.gz,.tgz';
    const fileLabel = node('span', text('archive_drop_hint'), 'muted');
    const applyFile = file => {
      if (!file) return;
      selectedFile = file;
      const kb = Math.max(1, Math.round(file.size / 1024));
      fileLabel.textContent = `${file.name} (${kb} KB)`;
    };
    fileInput.addEventListener('change', () => applyFile(fileInput.files?.[0]));
    drop.addEventListener('dragover', event => { event.preventDefault(); drop.classList.add('dragover'); });
    drop.addEventListener('dragleave', () => drop.classList.remove('dragover'));
    drop.addEventListener('drop', event => {
      event.preventDefault();
      drop.classList.remove('dragover');
      applyFile(event.dataTransfer?.files?.[0]);
    });
    drop.append(fileInput, fileLabel);

    const overwriteRow = node('label', undefined, 'checkbox-row');
    const overwriteBox = node('input');
    overwriteBox.type = 'checkbox';
    overwriteRow.append(overwriteBox, label('overwrite_existing'));

    content.append(field('archive_file', drop), overwriteRow);
    openDialog(label('upload_skill'), content, async () => {
      if (!selectedFile) throw new Error(text('archive_drop_hint'));
      const dataBase64 = await fileToBase64(selectedFile);
      return request('POST', 'skills/upload', {
        filename: selectedFile.name,
        data_base64: dataBase64,
        overwrite: overwriteBox.checked,
      });
    }, 'upload_btn');
  }

  function editPersona(persona) {
    const fields = node('div'), name = node('input'), prompt = node('textarea');
    name.type = 'text'; name.required = true; name.value = persona?.name || '';
    prompt.value = persona?.prompt || ''; prompt.rows = 10;
    fields.append(field('name', name), field('prompt', prompt));
    openDialog(label(persona ? 'edit' : 'new_persona'), fields, () => {
      const payload = { name: name.value.trim(), prompt: prompt.value };
      if (persona) payload.original_name = persona.name;
      return request(persona ? 'PUT' : 'POST', 'personas', payload);
    });
  }
  function confirmDelete(title, action, options = {}) {
    const content = node('div');
    const promptLine = node('p');
    promptLine.append(label(options.promptKey || 'confirm_delete'), ` ${title}`);
    content.append(promptLine);
    const submitKey = options.submitKey || 'delete';
    openDialog(label(submitKey), content, action, submitKey, 'ab-btn-danger');
  }
  function createMemoryDialog(target) {
    const content = node('div');
    const scopeInput = node('input', undefined, 'mono');
    scopeInput.type = 'text';
    scopeInput.required = true;
    scopeInput.placeholder = text(target === 'user' ? 'scope_user_hint' : 'scope_memory_hint');
    const instanceInput = node('input', undefined, 'mono');
    instanceInput.type = 'text';
    instanceInput.required = true;
    instanceInput.placeholder = text('instance_hint');
    const rows = node('div'), editors = [];
    const add = (value = '') => {
      const row = node('div', undefined, 'memory-entry'), input = node('textarea', undefined, 'entry-input');
      input.value = value; input.rows = 3; input.required = true;
      const editor = { input, removed: false }; editors.push(editor);
      row.append(input, button('delete', () => { editor.removed = true; row.remove(); }));
      rows.append(row);
    };
    add('');
    content.append(
      field('scope', scopeInput, target === 'user' ? 'scope_user_hint' : 'scope_memory_hint'),
      field('instance', instanceInput, 'instance_hint'),
      field('entries', rows),
      button('add_entry', () => add('')),
    );
    openDialog(label(target === 'user' ? 'new_user_profile' : 'new_memory'), content, () => {
      const entries = editors.filter(e => !e.removed).map(e => e.input.value.trim()).filter(Boolean);
      return request('POST', 'memory', {
        target,
        scope: scopeInput.value.trim(),
        instance: instanceInput.value.trim(),
        entries,
      });
    });
  }
  function legacyTaskAddress(target) {
    const parts = [`${text('instance')} ${target.instance}`, `${text('chat_id')} ${target.chat_id}`];
    if (target.thread_id) parts.push(`${text('thread_id')} ${target.thread_id}`);
    return node('div', parts.join(' · '), 'mono');
  }
  function openTaskDialog(existingTask) {
    const isEdit = Boolean(existingTask);
    const content = node('div');
    const chatInput = node('input', undefined, 'mono');
    chatInput.type = 'text';
    chatInput.required = true;
    chatInput.placeholder = 'tg1:private:123456';
    chatInput.value = existingTask?.target?.sid || '';

    const promptInput = node('textarea');
    promptInput.rows = 5;
    promptInput.required = true;
    promptInput.value = existingTask?.prompt || '';

    const triggerType = node('select');
    for (const [val, key] of [['cron', 'trigger_cron'], ['interval', 'trigger_interval'], ['at', 'trigger_at']]) {
      const opt = node('option', text(key));
      opt.value = val;
      triggerType.append(opt);
    }
    const initialType = existingTask?.at ? 'at' : existingTask?.interval_seconds ? 'interval' : 'cron';
    triggerType.value = initialType;

    const cronInput = node('input', undefined, 'mono');
    cronInput.type = 'text';
    cronInput.placeholder = '0 9 * * *';
    cronInput.value = existingTask?.cron || '';

    const tzInput = node('input', undefined, 'mono');
    tzInput.type = 'text';
    tzInput.placeholder = 'Asia/Shanghai';
    tzInput.value = existingTask?.timezone || '';

    const intervalInput = node('input', undefined, 'mono');
    intervalInput.type = 'number';
    intervalInput.min = '60';
    intervalInput.placeholder = '3600';
    intervalInput.value = existingTask?.interval_seconds ? String(existingTask.interval_seconds) : '';

    const atInput = node('input', undefined, 'mono');
    atInput.type = 'text';
    atInput.placeholder = new Date(Date.now() + 3600_000).toISOString();
    atInput.value = existingTask?.at || '';

    const cronGroup = node('div');
    cronGroup.append(field('trigger_cron', cronInput), field('timezone', tzInput));
    const intervalGroup = node('div');
    intervalGroup.append(field('trigger_interval', intervalInput));
    const atGroup = node('div');
    atGroup.append(field('trigger_at', atInput));

    const syncTrigger = () => {
      const mode = triggerType.value;
      cronGroup.hidden = mode !== 'cron';
      intervalGroup.hidden = mode !== 'interval';
      atGroup.hidden = mode !== 'at';
      cronInput.required = mode === 'cron';
      intervalInput.required = mode === 'interval';
      atInput.required = mode === 'at';
    };
    triggerType.addEventListener('change', syncTrigger);
    syncTrigger();

    content.append(
      field('chat_sid', chatInput, 'chat_sid_hint'),
      field('trigger_type', triggerType),
      cronGroup,
      intervalGroup,
      atGroup,
      field('task_prompt', promptInput),
    );
    if (existingTask?.target_problem) {
      const warning = node('div', undefined, 'warning-box');
      if (existingTask.legacy_target) warning.append(legacyTaskAddress(existingTask.legacy_target));
      warning.append(node('div', text(existingTask.target_problem)));
      content.prepend(warning);
    }
    openDialog(label(isEdit ? 'edit_task' : 'new_task'), content, () => {
      const payload = {
        sid: chatInput.value.trim(),
        prompt: promptInput.value.trim(),
      };
      if (isEdit) payload.key = existingTask.key;
      if (triggerType.value === 'cron') {
        payload.cron = cronInput.value.trim();
        if (tzInput.value.trim()) payload.timezone = tzInput.value.trim();
      } else if (triggerType.value === 'interval') {
        payload.interval_seconds = Number(intervalInput.value);
      } else {
        payload.at = atInput.value.trim();
      }
      return request(isEdit ? 'PUT' : 'POST', 'tasks', payload);
    });
  }
  function showMemory(record) {
    const content = node('div', undefined, 'paged-host'), error = errorRegion();
    const change = async operation => {
      error.hidden = true;
      try {
        const next = await request('PATCH', 'memory', { target: record.target, scope: record.scope, instance: record.instance, operations: [operation] });
        record.entries.splice(0, Infinity, ...next.entries);
        content.querySelector(':scope > .memory-editor')?.remove();
        lock(false);
        list.draw(operation.op === 'add' ? Infinity : undefined);
        renderList();
      } catch (failure) { errorAt(error, failure); }
    };
    // 编辑或确认期间锁住其余条目、搜索和翻页，未保存的内容不会因列表重画而丢失。
    const lock = active => {
      for (const part of dialog.querySelectorAll('.paged-row:not(.memory-editor, .memory-confirm), .paged-bar, .paged-footer')) part.inert = active;
    };
    // 原位编辑一条记忆；value 为空表示新增。
    const editor = (value, save, cancel) => {
      const row = node('div', undefined, 'paged-row memory-editor'), input = node('textarea'), actions = node('div', undefined, 'dialog-inline');
      input.value = value; input.rows = 4; input.setAttribute('aria-label', text('entries'));
      const submit = button('save', () => { if (input.value.trim()) void save(input.value.trim()); }, 'ab-btn-primary');
      actions.append(button('cancel', cancel), submit);
      row.append(input, actions);
      return row;
    };
    const renderRow = entry => {
      const row = node('div', undefined, 'paged-row'), actions = node('div', undefined, 'row-actions');
      const swap = next => { row.replaceWith(next); lock(true); next.querySelector('textarea, button').focus(); };
      const restore = next => { next.replaceWith(row); lock(false); };
      actions.append(
        iconButton('edit', 'pencil', () => {
          const next = editor(entry, value => value === entry ? restore(next) : change({ op: 'patch', old_text: entry, text: value }), () => restore(next));
          swap(next);
        }),
        iconButton('delete', 'trash-2', () => {
          const next = node('div', undefined, 'paged-row memory-confirm'), controls = node('div', undefined, 'dialog-inline');
          controls.append(button('cancel', () => restore(next)), button('delete', () => change({ op: 'remove', old_text: entry }), 'ab-btn-danger'));
          next.append(label('confirm_remove'), controls);
          swap(next);
        }, 'danger'),
      );
      row.append(node('p', entry, 'clamp'), actions);
      return row;
    };
    const add = button('add_entry', () => {
      const row = editor('', value => change({ op: 'add', text: value }), () => { row.remove(); lock(false); });
      list.element.before(row);
      lock(true);
      row.querySelector('textarea').focus();
    }, undefined, 'plus');
    const list = pagedList(record.entries, 8, renderRow, sectionIcons[record.target], { action: add });
    content.append(list.element, error);
    openBrowser(`${memoryTitle(record)} · ${record.instance}`, content, list.footer);
    list.draw();
  }
  function showTools(server) {
    const list = pagedList(server.tools, 8, tool => {
      const row = node('div', undefined, 'paged-row'), main = node('div', undefined, 'row-main'), head = node('div', undefined, 'row-head');
      head.append(
        node('strong', tool.name, 'mono'),
        node('span', text(['effect_unspecified', 'effect_read', 'effect_write', 'effect_destructive'][tool.effect]), ['ab-badge', 'ab-badge', 'ab-badge ab-badge-warning', 'ab-badge ab-badge-danger'][tool.effect]),
      );
      main.append(head);
      if (tool.description) main.append(node('p', tool.description, 'clamp one-line muted'));
      row.append(main, node('div', undefined, 'row-actions'));
      return row;
    }, 'wrench');
    openBrowser(server.name, list.element, list.footer);
    list.draw();
  }
  function formatDurationMs(value) {
    if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) return '';
    return `${Math.round(value)}ms`;
  }
  function renderToolCallCapsule(call) {
    const rawStatus = typeof call.status === 'string' ? call.status.trim().toLowerCase() : '';
    const statusVariant = rawStatus === 'ok' || rawStatus === 'error' || rawStatus === 'denied' ? rawStatus : 'unknown';
    const displayName = (typeof call.name === 'string' && call.name.trim())
      ? call.name.trim()
      : (typeof call.original_name === 'string' && call.original_name.trim())
        ? call.original_name.trim()
        : '—';
    const originalName = typeof call.original_name === 'string' ? call.original_name.trim() : '';

    const capsule = node('details', undefined, 'tool-call-capsule');
    capsule.dataset.status = statusVariant;

    const summary = node('summary', undefined, 'tool-call-summary');
    const chevron = node('span', undefined, 'tool-call-chevron');
    chevron.setAttribute('aria-hidden', 'true');
    const nameEl = node('span', displayName, 'tool-call-name mono');

    const meta = node('span', undefined, 'tool-call-meta');
    const badge = node('span', undefined, `tool-call-status status-${statusVariant}`);
    const dot = node('span', undefined, 'tool-call-dot');
    dot.setAttribute('aria-hidden', 'true');
    badge.append(dot);
    if (statusVariant === 'ok' || statusVariant === 'error' || statusVariant === 'denied') {
      badge.append(label(`tool_status_${statusVariant}`));
    } else {
      badge.append(node('span', rawStatus || '—'));
    }
    meta.append(badge);

    const durationText = formatDurationMs(call.duration_ms);
    if (durationText) {
      meta.append(node('span', durationText, 'tool-call-duration mono'));
    }

    summary.append(chevron, nameEl, meta);
    capsule.append(summary);

    const body = node('div', undefined, 'tool-call-body');
    if (originalName && originalName !== displayName) {
      const origRow = node('div', undefined, 'tool-call-meta-row');
      const origLabel = label('tool_original_name');
      origLabel.className = 'tool-call-meta-label';
      origRow.append(origLabel, node('code', originalName, 'tool-call-original mono'));
      body.append(origRow);
    }

    const appendSection = (titleKey, rawValue) => {
      const sectionEl = node('div', undefined, 'tool-call-section');
      const heading = label(titleKey);
      heading.className = 'tool-call-section-label';
      sectionEl.append(heading);
      const valueText = typeof rawValue === 'string' ? rawValue : (rawValue == null ? '' : String(rawValue));
      if (valueText) {
        sectionEl.append(node('pre', valueText, 'tool-call-code mono'));
      } else {
        const emptyEl = label('tool_empty_value');
        emptyEl.className = 'tool-call-empty muted';
        sectionEl.append(emptyEl);
      }
      body.append(sectionEl);
    };

    appendSection('tool_args', call.args_summary);
    appendSection('tool_result', call.result_summary);

    capsule.append(body);
    return capsule;
  }
  function renderToolCalls(toolCalls) {
    const validCalls = toolCalls.filter(call => call && typeof call === 'object');
    if (!validCalls.length) return null;
    const wrap = node('details', undefined, 'tool-calls');
    const heading = node('summary', undefined, 'tool-calls-head'), chevron = node('span', undefined, 'tool-call-chevron');
    chevron.setAttribute('aria-hidden', 'true');
    heading.append(chevron, label('tool_calls'), node('span', String(validCalls.length), 'tool-calls-count mono'));
    wrap.append(heading);
    const list = node('div', undefined, 'tool-calls-list');
    for (const call of validCalls) list.append(renderToolCallCapsule(call));
    wrap.append(list);
    return wrap;
  }
  function conversationRow(stored) {
    const entry = stored?.entry || {}, row = node('article', undefined, 'paged-row conversation-entry');
    const main = node('div', undefined, 'row-main'), head = node('div', undefined, 'conversation-entry-head');
    if (entry.role) {
      const rawRole = String(entry.role).toLowerCase();
      const roleEl = node('span', String(entry.role), 'entry-role');
      roleEl.dataset.role = rawRole === 'user' || rawRole === 'assistant' || rawRole === 'system' ? rawRole : 'other';
      head.append(roleEl);
    }
    if (entry.kind === 'context_compaction') {
      const kindEl = label('compaction');
      kindEl.className = 'entry-kind';
      head.append(kindEl);
    } else if (entry.kind) {
      head.append(node('span', String(entry.kind), 'entry-kind mono'));
    }
    if (entry.speaker) head.append(node('span', String(entry.speaker), 'entry-speaker'));
    head.append(node('span', `#${stored.seq}`, 'entry-seq mono'));
    main.append(head);
    if (entry.compression) {
      main.append(node('p', `${text('covered_through')}: #${entry.compression.through_sequence} · ${text('compression_' + entry.compression.mode)}`, 'muted secondary'));
    }
    if (entry.content) main.append(node('p', entry.content, 'clamp conversation-content'));
    if (Array.isArray(entry.tool_calls) && entry.tool_calls.length) {
      const capsules = renderToolCalls(entry.tool_calls);
      if (capsules) main.append(capsules);
    }
    if (entry.images?.length) {
      const images = node('p', undefined, 'conversation-images mono');
      images.append(label('images'), `: ${entry.images.map(number => `#${number}`).join(', ')}`);
      main.append(images);
    }
    row.append(main, node('div', undefined, 'row-actions'));
    return row;
  }
  async function showConversation(key) {
    const content = node('div', undefined, 'paged-host'), progress = skeleton(3), error = errorRegion();
    const entries = [], list = pagedList(entries, 10, conversationRow, 'messages-square', { fromEnd: true });
    content.append(progress, error);
    openBrowser(key, content, list.footer);
    try {
      let more, from = 0;
      do {
        const result = await request('GET', `conversation?${new URLSearchParams({ key, from_seq: String(from) })}`);
        if (!dialog.open || !content.isConnected) return;
        entries.push(...(result.entries || []));
        from = result.next_seq; more = result.more;
      } while (more);
      // 打开时停在最新一条，往前翻是更早的记录。
      content.prepend(list.element);
      list.draw(Infinity);
      const rows = list.element.querySelector('.paged-list');
      rows.scrollTop = rows.scrollHeight;
    } catch (failure) { errorAt(error, failure); }
    finally { progress.remove(); }
  }
  // 各页共用的记录卡片：图标与标题在上，正文居中，附加信息和操作在底部。
  function card({ iconName, title, badge, subtitle, body = [], meta = [], actions = [], problem = false, open }) {
    const element = node('article', undefined, problem ? 'record problem' : 'record');
    if (open) {
      // 键盘操作由卡片里的「查看」按钮承担。
      element.classList.add('clickable');
      element.addEventListener('click', event => { if (!event.target.closest('button') && !window.getSelection().toString()) open(); });
    }
    const head = node('div', undefined, 'record-head'), tile = node('span', undefined, 'icon-tile'), identity = node('div', undefined, 'identity');
    tile.append(icon(problem ? 'triangle-alert' : iconName));
    const heading = node('strong'); heading.title = title;
    // 会话 ID 和路径优先在分隔符后换行。
    for (const part of title.split(/(?<=[:@#/])/)) heading.append(part, node('wbr'));
    identity.append(heading);
    if (subtitle) { const line = node('div', subtitle, 'muted secondary mono'); line.title = subtitle; identity.append(line); }
    head.append(tile, identity);
    if (badge) head.append(badge);
    element.append(head, ...body);
    if (open || (!body.length && !meta.length && actions.length)) {
      // 可点开的记录和只有标题的记录，操作放在标题行。
      const controls = node('div', undefined, 'row-actions');
      controls.append(...actions);
      head.append(controls);
    } else if (meta.length || actions.length) {
      const foot = node('div', undefined, 'record-foot'), details = node('div', undefined, 'record-meta'), controls = node('div', undefined, 'row-actions');
      details.append(...meta); controls.append(...actions);
      foot.append(details, controls);
      element.append(foot);
    }
    return element;
  }
  const memoryTitle = record => record.scope.endsWith(`@${record.instance}`) ? record.scope.slice(0, -record.instance.length - 1) : record.scope;
  // 卡片上每条记忆只占一行，最多三条，完整内容在详情里看。
  function memoryPreview(entries) {
    const list = node('ul', undefined, 'memory-preview');
    for (const entry of entries.slice(0, 3)) list.append(node('li', entry));
    if (entries.length > 3) list.append(node('li', text('more_entries').replace('{count}', entries.length - 3), 'muted'));
    return list;
  }
  const sectionIcons = { conversations: 'messages-square', memory: 'notebook-pen', user: 'id-card' };
  // MCP 将配置问题置顶，技能页将问题排在可用技能之后。
  function pageRecords() {
    const asProblem = problem => ({ ...problem, problem: true });
    switch (page) {
      case 'personas': return state.personas;
      case 'mcp': return [...(state.problems || []).map(asProblem), ...state.servers];
      case 'skills': return [...state.skills, ...state.problems.map(asProblem)];
      case 'tasks': return state.tasks;
      default:
        if (section === 'conversations') return state.conversations;
        return state.records.filter(record => record.target === section);
    }
  }

  function formatInterval(seconds) {
    const [unit, size] = [['day', 86400], ['hour', 3600], ['minute', 60], ['second', 1]].find(([, size]) => seconds % size === 0);
    const value = new Intl.NumberFormat(document.documentElement.lang, { style: 'unit', unit, unitDisplay: 'long' }).format(seconds / size);
    return text('every').replace('{value}', value);
  }
  function taskCard(task) {
    const trigger = task.at ? new Date(task.at).toLocaleString() : task.interval_seconds ? formatInterval(task.interval_seconds) : [task.cron, task.timezone].filter(Boolean).join(' · ');
    const details = node('dl', undefined, 'details');
    for (const [key, value] of [
      ['trigger', trigger],
      ['next_at', task.next_at ? new Date(task.next_at).toLocaleString() : '—'],
      ['creator', `${task.creator.instance} · ${task.creator.user}`],
      ['created_at', new Date(task.created_at).toLocaleString()],
    ]) details.append(node('dt', text(key)), node('dd', value));
    const body = [];
    if (task.target_problem) {
      const warning = node('div', undefined, 'warning-box');
      if (task.legacy_target) warning.append(legacyTaskAddress(task.legacy_target));
      warning.append(node('div', text(task.target_problem)));
      if (task.target_error) warning.append(node('div', task.target_error, 'secondary'));
      body.push(warning);
    }
    return card({
      iconName: 'calendar-clock', title: task.prompt, subtitle: task.target.sid, body: [...body, details],
      meta: [node('span', task.key, 'muted mono secondary')],
      actions: [
        iconButton('edit', 'pencil', () => openTaskDialog(task)),
        iconButton('delete', 'trash-2', () => confirmDelete(task.prompt, () => request('DELETE', `tasks?${new URLSearchParams({ key: task.key })}`)), 'danger'),
      ],
    });
  }
  // 当前页面没有任何记录时的图标、标题和说明。
  function emptyPage() {
    switch (page) {
      case 'personas': return emptyState('user-round', text('empty_personas'), text('empty_personas_hint'));
      case 'mcp': return emptyState('plug', text('empty_mcp'), text('mcp_hint'));
      case 'skills': return emptyState('sparkles', text('empty_skills'), text('skill_hint'));
      case 'tasks': return emptyState('calendar-clock', text('empty_tasks'), text('empty_tasks_hint'));
      default: return emptyState(sectionIcons[section], text(`empty_${section}`), text(`empty_${section}_hint`));
    }
  }

  function renderList() {
    const list = document.querySelector('#list'), footer = document.querySelector('#pagination');
    if (!list) return;
    if (!state) { list.replaceChildren(skeleton(4)); return; }
    list.replaceChildren(); footer.replaceChildren();
    const targets = page === 'tasks' ? [...new Set(state.tasks.map(task => task.target.sid).filter(Boolean))] : [];
    if (targetFilter && !targets.includes(targetFilter)) targetFilter = '';
    const query = filter.toLocaleLowerCase(), all = pageRecords();
    const records = all.filter(record =>
      JSON.stringify(record).toLocaleLowerCase().includes(query) &&
      (!targetFilter || record.target?.sid === targetFilter)
    );
    const pages = Math.max(1, Math.ceil(records.length / pageSize));
    currentPage = Math.min(currentPage, pages);
    const visibleRecords = records.slice((currentPage - 1) * pageSize, currentPage * pageSize);
    if (!records.length) {
      list.append(all.length ? emptyState('search', text('no_match')) : emptyPage());
    } else {
      list.append(...visibleRecords.map(recordCard));
    }
    const hint = document.querySelector('#page-hint');
    if (hint) hint.hidden = !all.length;
    if (pages > 1) footer.append(pager(currentPage, pages, next => { currentPage = next; renderList(); }));
    if (page === 'tasks') {
      const select = document.querySelector('#target-filter');
      select.hidden = targets.length < 2;
      select.replaceChildren(node('option', text('target'))); select.firstChild.value = '';
      for (const target of targets) { const option = node('option', target); option.value = target; select.append(option); }
      select.value = targetFilter;
    }
  }

  function recordCard(record) {
    if (page === 'tasks') return taskCard(record);
    if (page === 'personas') return card({
      iconName: 'user-round', title: record.name, body: [node('p', record.prompt, 'summary')],
      meta: record.references.map(ref => node('span', `${ref.name} · ${ref.sessions} ${text('sessions')}`, 'ab-badge')),
      actions: [
        iconButton('edit', 'pencil', () => editPersona(record)),
        iconButton('delete', 'trash-2', () => confirmDelete(record.name, () => request('DELETE', `personas?${new URLSearchParams({ name: record.name })}`)), 'danger'),
      ],
    });
    if (page === 'mcp') return mcpCard(record);
    if (page === 'skills') return skillCard(record);
    // 会话键形如 <会话>@<实例>，群成员各自独立时再加 @<用户>。
    const separator = section === 'conversations' ? record.key.indexOf('@') : -1;
    if (section === 'conversations') return card({
      iconName: sectionIcons[section],
      title: separator > 0 ? record.key.slice(0, separator) : record.key,
      subtitle: separator > 0 ? record.key.slice(separator + 1).replace('@', ' · ') : undefined,
      open: () => showConversation(record.key),
      actions: [
        iconButton('view', 'eye', () => showConversation(record.key)),
        iconButton('clear', 'eraser', () => confirmDelete(record.key, () => request('DELETE', `conversation?${new URLSearchParams({ key: record.key })}`), { promptKey: 'confirm_clear_conversation', submitKey: 'clear' }), 'danger'),
      ],
    });
    return card({
      iconName: sectionIcons[section], title: memoryTitle(record), subtitle: record.instance, body: [memoryPreview(record.entries)],
      open: () => showMemory(record),
      actions: [
        iconButton('view', 'eye', () => showMemory(record)),
        iconButton('delete', 'trash-2', () => confirmDelete(record.scope, () => request('DELETE', 'memory', { target: record.target, scope: record.scope, instance: record.instance })), 'danger'),
      ],
    });
  }
  function problemText(message) { return node('p', message, 'error secondary'); }
  function toolCount(server) {
    const control = iconButton('tools', 'wrench', () => showTools(server), 'tool-count');
    control.setAttribute('aria-label', `${text('tools')} ${server.tools.length}`);
    control.append(String(server.tools.length));
    return control;
  }
  function mcpCard(record) {
    if (record.problem) return card({ title: record.name || 'mcp.json', body: [problemText(record.message)], problem: true });
    const status = node('span', undefined, `status ${record.status}`);
    status.append(node('span', undefined, 'status-dot'), text(record.status));
    return card({
      iconName: 'plug', title: record.name, badge: status,
      subtitle: record.transport === 'stdio' ? record.command : record.url,
      body: record.error ? [problemText(record.error)] : [],
      meta: [toolCount(record)],
      actions: [
        iconButton('reconnect', 'refresh-cw', async event => {
          const control = event.currentTarget;
          control.disabled = true;
          try {
            const next = await request('POST', 'mcp/reconnect', { name: record.name });
            state.servers[state.servers.indexOf(record)] = next;
            renderList();
          } catch (failure) {
            errorAt(document.querySelector('#page-error'), failure);
          } finally {
            control.disabled = false;
          }
        }),
        iconButton('edit', 'pencil', () => openMCPDialog(record, 'manual')),
        iconButton('delete', 'trash-2', () => confirmDelete(record.name, () => request('DELETE', `mcp?${new URLSearchParams({ name: record.name })}`)), 'danger'),
      ],
    });
  }
  function skillCard(record) {
    const source = record.source || (record.problem ? '' : record.managed ? 'managed' : 'external');
    const badge = source && node('span', text(source === 'external' ? 'external_source' : 'managed_source'), 'ab-badge');
    if (record.problem) return card({
      title: record.path, body: [problemText(record.message)], meta: badge ? [badge] : [], problem: true,
      actions: record.deletable
        ? [iconButton('delete', 'trash-2', () => confirmDelete(record.path, () => request('DELETE', `skills?${new URLSearchParams({ source: record.source || 'managed', dir: record.dir_name })}`)), 'danger')]
        : [],
    });
    return card({
      iconName: 'sparkles', title: record.name, body: [node('p', record.description, 'summary')], meta: [badge],
      actions: [
        iconButton('edit', 'pencil', () => openSkillEditor(record, false)),
        iconButton('delete', 'trash-2', () => confirmDelete(record.name, () => request('DELETE', `skills?${new URLSearchParams({ name: record.name, source, dir: record.dir_name || record.name })}`)), 'danger'),
      ],
    });
  }

  function mount() {
    const previousError = document.querySelector('#page-error');
    const toolbar = node('div', undefined, 'toolbar'), search = node('input'), searchBox = node('div', undefined, 'search'), actions = node('div', undefined, 'toolbar-actions');
    search.type = 'search'; search.placeholder = text('search'); search.setAttribute('aria-label', text('search')); search.value = filter;
    search.addEventListener('input', () => { filter = search.value; currentPage = 1; renderList(); });
    searchBox.append(icon('search'), search);
    toolbar.append(searchBox);
    if (page === 'tasks') {
      const select = node('select'); select.id = 'target-filter'; select.setAttribute('aria-label', text('target'));
      select.addEventListener('change', () => { targetFilter = select.value; currentPage = 1; renderList(); });
      toolbar.append(select);
    }
    if (page === 'memory') {
      const tabs = node('div', undefined, 'tabs');
      for (const key of ['conversations', 'memory', 'user']) {
        const tab = button(key, () => { section = key; currentPage = 1; mount(); });
        if (section === key) tab.setAttribute('aria-current', 'page');
        tabs.append(tab);
      }
      toolbar.prepend(tabs);
    }
    actions.append(iconButton('refresh', 'refresh-cw', () => { void refresh(); }));
    if (page === 'personas') actions.append(button('new_persona', () => editPersona(), 'ab-btn-primary', 'plus'));
    if (page === 'mcp') {
      actions.append(
        button('import_clipboard', () => openMCPDialog(null, 'import'), undefined, 'clipboard-paste'),
        button('add_mcp', () => openMCPDialog(null, 'manual'), 'ab-btn-primary', 'plus'),
      );
    }
    if (page === 'skills') {
      actions.append(
        button('upload_skill', () => openSkillUpload(), undefined, 'upload'),
        button('new_skill', () => openSkillEditor(null, false), 'ab-btn-primary', 'plus'),
      );
    }
    if (page === 'memory' && (section === 'memory' || section === 'user')) {
      actions.append(button(section === 'user' ? 'new_user_profile' : 'new_memory', () => createMemoryDialog(section), 'ab-btn-primary', 'plus'));
    }
    if (page === 'tasks') {
      actions.append(button('new_task', () => openTaskDialog(null), 'ab-btn-primary', 'plus'));
    }
    toolbar.append(actions);
    const error = errorRegion(); error.id = 'page-error';
    if (previousError && !previousError.hidden) { error.textContent = previousError.textContent; error.hidden = false; }
    else if (loadFailure) { errorAt(error, loadFailure); loadFailure = null; }
    const list = node('section', undefined, 'list'); list.id = 'list';
    const footer = node('footer'); footer.id = 'pagination';
    app.replaceChildren(toolbar, error, list, footer);
    if (page === 'skills' || page === 'mcp') {
      const hint = node('p', text(page === 'mcp' ? 'mcp_hint' : 'skill_hint'), 'muted secondary');
      hint.id = 'page-hint'; hint.hidden = true;
      app.append(hint);
    }
    renderList();
  }
  async function translate() {
    const version = ++localeVersion;
    try {
      const entries = await Promise.all(keys.map(async key => [key, await api.t(`pages.${key}`)]));
      if (version !== localeVersion) return;
      words = Object.fromEntries(entries);
      mount();
      for (const element of dialog.querySelectorAll('[data-i18n]')) element.textContent = text(element.dataset.i18n);
    } catch (failure) { if (version !== localeVersion) return; mount(); errorAt(document.querySelector('#page-error'), failure); }
  }
  api.onLocale(locale => { document.documentElement.lang = locale; void translate(); });
  api.onTheme(theme => { document.documentElement.style.colorScheme = theme; });
  app.replaceChildren(skeleton(4));
  void load();
})();
