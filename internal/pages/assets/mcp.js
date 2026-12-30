'use strict';
window.mcpPage = ({
  text, node, label, button, iconButton, emptyState, errorAt, request, pagedList,
  openBrowser, openDialog, field, confirmDelete, card, renderList, problemText, asProblem, getState,
}) => {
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
            const { servers } = getState();
            servers[servers.indexOf(record)] = next;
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
  return {
    records: state => [...(state.problems || []).map(asProblem), ...state.servers],
    card: mcpCard,
    empty: () => emptyState('plug', text('empty_mcp')),
    actions(actions) {
      actions.append(
        button('import_clipboard', () => openMCPDialog(null, 'import'), undefined, 'clipboard-paste'),
        button('add_mcp', () => openMCPDialog(null, 'manual'), 'ab-btn-primary', 'plus'),
      );
    },
  };
};
