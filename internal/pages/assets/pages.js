// Agent 页面只通过套件桥读取数据，所有用户内容均作为文本节点呈现。
'use strict';
(() => {
  const page = new URL(document.baseURI).pathname.split('/').pop();
  const app = document.querySelector('#app');
  const dialog = document.querySelector('#dialog');
  const api = window.AlonaBot;
  const keys = [
    'search', 'refresh', 'empty', 'loading', 'new_persona', 'edit', 'delete', 'cancel', 'save',
    'name', 'prompt', 'references', 'sessions', 'reconnect', 'tools', 'reload', 'skill_hint',
    'problems', 'memory', 'user', 'conversations', 'view', 'scope', 'instance', 'entries',
    'add_entry', 'confirm_delete', 'task', 'creator', 'target', 'trigger', 'next_at',
    'created_at', 'close', 'disconnected', 'connected', 'error', 'count', 'images', 'role',
    'kind', 'speaker', 'compaction', 'covered_through', 'compression_truncate', 'compression_summary',
    'add_mcp', 'import_clipboard', 'manual_config', 'clipboard_import', 'transport', 'transport_stdio_desc', 'transport_http_desc', 'transport_sse_desc', 'command',
    'args', 'args_hint', 'url', 'env', 'headers', 'add_pair', 'key_placeholder',
    'value_placeholder', 'secret_keep_placeholder', 'read_clipboard', 'clipboard_placeholder',
    'clipboard_unsupported', 'clipboard_empty', 'parse_invalid', 'detected_servers',
    'fill_manual', 'import_now', 'config_source', 'new_skill', 'upload_skill', 'description',
    'skill_body', 'skill_name_hint', 'skill_body_placeholder', 'archive_file',
    'archive_drop_hint', 'overwrite_existing', 'uploading', 'upload_btn', 'external_source',
    'actions', 'clear', 'confirm_clear_conversation', 'persona_delete_warning', 'mcp_hint',
    'managed_source', 'skill_source', 'new_memory', 'new_user_profile', 'scope_memory_hint',
    'scope_user_hint', 'instance_hint', 'new_task', 'edit_task', 'chat_sid', 'chat_sid_hint',
    'task_telegram_type_unconfirmed', 'task_target_invalid', 'chat_id', 'thread_id',
    'trigger_type', 'trigger_cron', 'trigger_interval', 'trigger_at', 'timezone', 'task_prompt',
    'tool_calls', 'tool_status_ok', 'tool_status_error', 'tool_status_denied',
    'tool_original_name', 'tool_args', 'tool_result', 'tool_empty_value',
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
  function button(key, action, className) {
    const element = node('button', undefined, className);
    element.type = 'button';
    element.append(label(key));
    element.addEventListener('click', action);
    return element;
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
  async function load() {
    const previousError = document.querySelector('#page-error');
    if (previousError) previousError.hidden = true;
    app.setAttribute('aria-busy', 'true');
    try {
      let next;
      if (page === 'memory') {
        const [conversations, memory] = await Promise.all([request('GET', 'conversation'), request('GET', 'memory')]);
        next = { ...conversations, ...memory };
      } else next = await request('GET', page);
      state = next;
      renderList();
    } catch (failure) {
      // 翻译完成或切换标签会重建提示区，请求结束时再取当前节点。
      const error = document.querySelector('#page-error');
      if (error) errorAt(error, failure);
      else loadFailure = failure;
    } finally {
      app.setAttribute('aria-busy', 'false');
    }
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
    actions.append(button('cancel', () => dialog.close()));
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
          node('span', item.transport, 'ab-tag'),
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
    if (options.warning) {
      content.append(node('div', options.warning, 'warning-box'));
    }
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
  function editMemory(record) {
    const content = node('div'), rows = node('div'), editors = [];
    const add = (value, original) => {
      const row = node('div', undefined, 'memory-entry'), input = node('textarea', undefined, 'entry-input');
      input.value = value; input.rows = 3; input.required = true;
      const editor = { input, original, removed: false }; editors.push(editor);
      row.append(input, button('delete', () => { editor.removed = true; row.remove(); }));
      rows.append(row);
    };
    record.entries.forEach(entry => add(entry, entry));
    content.append(node('p', `${record.scope} · ${record.instance}`, 'mono'), rows, button('add_entry', () => add('')));
    openDialog(label(record.target), content, () => {
      const operations = editors.flatMap(editor => {
        if (editor.original === undefined) return editor.removed ? [] : [{ op: 'add', text: editor.input.value }];
        if (editor.removed) return [{ op: 'remove', old_text: editor.original }];
        return editor.input.value === editor.original ? [] : [{ op: 'patch', old_text: editor.original, text: editor.input.value }];
      });
      if (!operations.length) return Promise.resolve();
      return request('PATCH', 'memory', { target: record.target, scope: record.scope, instance: record.instance, operations });
    });
  }
  function showTools(server) {
    const content = node('div', undefined, 'tool-list');
    for (const tool of server.tools) {
      const row = node('article');
      row.append(node('strong', tool.name, 'mono'), node('span', ['Unspecified', 'ReadOnly', 'Write', 'Destructive'][tool.effect], 'ab-tag'), node('p', tool.description));
      content.append(row);
    }
    if (!server.tools.length) content.append(label('empty'));
    openDialog(server.name, content);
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
    const wrap = node('div', undefined, 'tool-calls');
    const heading = node('div', undefined, 'tool-calls-head');
    heading.append(label('tool_calls'), node('span', String(validCalls.length), 'tool-calls-count mono'));
    wrap.append(heading);
    const list = node('div', undefined, 'tool-calls-list');
    for (const call of validCalls) list.append(renderToolCallCapsule(call));
    wrap.append(list);
    return wrap;
  }
  async function showConversation(key) {
    const content = node('div', undefined, 'conversation'), progress = skeleton(3), error = errorRegion();
    content.append(progress, error);
    openDialog(key, content);
    dialog.classList.add('dialog-conversation');
    const form = dialog.querySelector('form');
    form.lastChild.replaceChildren(button('close', () => dialog.close()));
    let from = 0, renderedCount = 0;
    try {
      let more;
      do {
        const result = await request('GET', `conversation?${new URLSearchParams({ key, from_seq: String(from) })}`);
        if (!dialog.open || !content.isConnected) return;
        for (const stored of (result.entries || [])) {
          const entry = stored?.entry || {}, article = node('article', undefined, 'conversation-entry');
          const head = node('div', undefined, 'conversation-entry-head');
          head.append(node('span', `#${stored.seq}`, 'entry-seq mono'));
          if (entry.role) {
            const rawRole = String(entry.role).toLowerCase();
            const roleVariant = rawRole === 'user' || rawRole === 'assistant' || rawRole === 'system' ? rawRole : 'other';
            const roleEl = node('span', String(entry.role), 'entry-role');
            roleEl.dataset.role = roleVariant;
            head.append(roleEl);
          }
          if (entry.kind === 'context_compaction') {
            const kindEl = label('compaction');
            kindEl.className = 'entry-kind';
            head.append(kindEl);
          } else if (entry.kind) {
            head.append(node('span', String(entry.kind), 'entry-kind mono'));
          }
          if (entry.speaker) head.append(node('span', String(entry.speaker), 'entry-speaker mono'));
          article.append(head);
          if (entry.compression) {
            article.append(node('p', `${text('covered_through')}: #${entry.compression.through_sequence} · ${text('compression_' + entry.compression.mode)}`, 'muted secondary'));
          }
          if (entry.content) article.append(node('pre', entry.content, 'conversation-content'));
          if (Array.isArray(entry.tool_calls) && entry.tool_calls.length) {
            const capsules = renderToolCalls(entry.tool_calls);
            if (capsules) article.append(capsules);
          }
          if (entry.images?.length) {
            const images = node('p', undefined, 'conversation-images mono');
            images.append(label('images'), `: ${entry.images.map(number => `#${number}`).join(', ')}`);
            article.append(images);
          }
          content.append(article);
          renderedCount++;
        }
        from = result.next_seq; more = result.more;
      } while (more);
      if (!renderedCount) content.append(node('p', text('empty'), 'empty muted'));
    } catch (failure) { errorAt(error, failure); }
    finally { progress.remove(); }
  }
  function card(primary, secondary, actions, extra, badgeKey) {
    const row = node('article', undefined, 'list-row'), identity = node('div', undefined, 'identity');
    const titleLine = node('div', undefined, 'identity-head');
    titleLine.append(node('strong', primary));
    if (badgeKey) titleLine.append(node('span', text(badgeKey), 'ab-tag'));
    identity.append(titleLine);
    if (secondary) identity.append(node('div', secondary, 'muted secondary'));
    row.append(identity);
    if (extra) row.append(extra);
    const controls = node('div', undefined, 'row-actions');
    controls.append(...actions);
    row.append(controls);
    return row;
  }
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

  function taskTable(visibleRecords) {
    const table = node('table'), head = node('thead'), tr = node('tr');
    const columns = ['task', 'target', 'creator', 'trigger', 'next_at'];
    for (const key of [...columns, 'actions']) tr.append(node('th', text(key)));
    head.append(tr);
    table.append(head);
    const body = node('tbody');
    for (const task of visibleRecords) {
      const row = node('tr');
      const trigger = task.at || (task.interval_seconds ? `${task.interval_seconds}s` : `${task.cron || ''} ${task.timezone || ''}`);
      const values = [task.prompt, task.target.sid, `${task.creator.instance} · ${task.creator.user}`, trigger, task.next_at ? new Date(task.next_at).toLocaleString() : '—'];
      values.forEach((value, index) => { const cell = node('td', value); cell.dataset.label = text(columns[index]); row.append(cell); });
      if (task.target_problem) {
        const cell = row.cells[1];
        if (task.legacy_target) cell.append(legacyTaskAddress(task.legacy_target));
        cell.append(node('span', text(task.target_problem), 'muted'));
        if (task.target_error) cell.append(node('div', task.target_error, 'muted secondary'));
      }
      row.firstChild.append(node('div', task.key, 'muted mono secondary'), node('div', `${text('created_at')}: ${new Date(task.created_at).toLocaleString()}`, 'muted secondary'));
      const actions = node('td'); actions.dataset.label = text('actions');
      const actionWrap = node('div', undefined, 'row-actions');
      actionWrap.append(
        button('edit', () => openTaskDialog(task)),
        button('delete', () => confirmDelete(task.prompt, () => request('DELETE', `tasks?${new URLSearchParams({ key: task.key })}`)), 'ab-btn-danger'),
      );
      actions.append(actionWrap);
      row.append(actions); body.append(row);
    }
    table.append(body);
    return table;
  }

  function renderList() {
    const list = document.querySelector('#list'), footer = document.querySelector('#pagination');
    if (!list) return;
    if (!state) { list.replaceChildren(skeleton(4)); return; }
    list.replaceChildren(); footer.replaceChildren();
    const query = filter.toLocaleLowerCase();
    const records = pageRecords().filter(record =>
      JSON.stringify(record).toLocaleLowerCase().includes(query) &&
      (!targetFilter || record.target?.sid === targetFilter)
    );
    const pages = Math.max(1, Math.ceil(records.length / pageSize));
    currentPage = Math.min(currentPage, pages);
    const visibleRecords = records.slice((currentPage - 1) * pageSize, currentPage * pageSize);
    if (!records.length) {
      list.append(node('p', text('empty'), 'empty muted'));
    } else if (page === 'tasks') {
      list.append(taskTable(visibleRecords));
    } else {
      renderCards(list, visibleRecords);
    }
    if (records.length) footer.append(node('span', `${text('count')}: ${records.length}`, 'muted'));
    if (pages > 1) {
      const controls = node('nav', undefined, 'page-numbers'); controls.setAttribute('aria-label', text('entries'));
      for (let number = 1; number <= pages; number++) {
        const control = node('button', String(number)); control.type = 'button';
        if (number === currentPage) { control.setAttribute('aria-current', 'page'); control.disabled = true; }
        control.addEventListener('click', () => { currentPage = number; renderList(); });
        controls.append(control);
      }
      footer.append(controls);
    }
    if (page === 'tasks') {
      const select = document.querySelector('#target-filter'), selected = select.value;
      select.replaceChildren(node('option', text('target'))); select.firstChild.value = '';
      for (const target of [...new Set(state.tasks.map(task => task.target.sid).filter(Boolean))]) { const option = node('option', target); option.value = target; select.append(option); }
      select.value = selected;
    }
  }

  function renderCards(list, visibleRecords) {
    for (const record of visibleRecords) {
      if (page === 'personas') {
        const references = record.references.map(ref => `${ref.name} · ${ref.sessions} ${text('sessions')}`).join(', ');
        const summary = node('p', record.prompt, 'summary'); summary.title = record.prompt;
        const deleteWarning = record.references.length
          ? `${text('persona_delete_warning')}\n${record.references.map(ref => `• ${ref.name} (${ref.sessions} ${text('sessions')})`).join('\n')}`
          : '';
        list.append(card(record.name, references, [
          button('edit', () => editPersona(record)),
          button('delete', () => confirmDelete(record.name, () => request('DELETE', `personas?${new URLSearchParams({ name: record.name })}`), { warning: deleteWarning }), 'ab-btn-danger'),
        ], summary));
      } else if (page === 'mcp') {
        if (record.problem) {
          list.append(card(record.name || 'mcp.json', record.message, []));
          list.lastChild.classList.add('problem');
        } else {
          const status = node('div', `${text(record.status)} · ${record.tools.length} ${text('tools')}`, `status ${record.status}`);
          if (record.error) status.append(node('p', record.error, 'error'));
          const rowActions = [
            button('tools', () => showTools(record)),
            button('reconnect', async event => {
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
            button('edit', () => openMCPDialog(record, 'manual')),
            button('delete', () => confirmDelete(record.name, () => request('DELETE', `mcp?${new URLSearchParams({ name: record.name })}`)), 'ab-btn-danger'),
          ];
          const detail = record.transport === 'stdio'
            ? `${record.transport}${record.command ? ` · ${record.command}` : ''}`
            : `${record.transport}${record.url ? ` · ${record.url}` : ''}`;
          list.append(card(record.name, detail, rowActions, status));
        }
      } else if (page === 'skills') {
        if (record.problem) {
          const problemActions = record.deletable
            ? [button('delete', () => confirmDelete(record.path, () => request('DELETE', `skills?${new URLSearchParams({ source: record.source || 'managed', dir: record.dir_name })}`)), 'ab-btn-danger')]
            : [];
          list.append(card(record.path, record.message, problemActions, undefined, record.source === 'external' ? 'external_source' : record.source === 'managed' ? 'managed_source' : undefined));
          list.lastChild.classList.add('problem');
        } else {
          const src = record.source || (record.managed ? 'managed' : 'external');
          const skillActions = [
            button('edit', () => openSkillEditor(record, false)),
            button('delete', () => confirmDelete(record.name, () => request('DELETE', `skills?${new URLSearchParams({ name: record.name, source: src, dir: record.dir_name || record.name })}`)), 'ab-btn-danger'),
          ];
          list.append(card(record.name, record.description, skillActions, undefined, src === 'external' ? 'external_source' : 'managed_source'));
        }
      } else if (section === 'conversations') {
        list.append(card(record.key, '', [
          button('view', () => showConversation(record.key)),
          button('clear', () => confirmDelete(record.key, () => request('DELETE', `conversation?${new URLSearchParams({ key: record.key })}`), { promptKey: 'confirm_clear_conversation', submitKey: 'clear' }), 'ab-btn-danger'),
        ]));
      } else {
        const preview = node('pre', record.entries.join('\n'), 'memory-preview');
        list.append(card(record.scope, record.instance, [button('edit', () => editMemory(record)), button('delete', () => confirmDelete(record.scope, () => request('DELETE', 'memory', { target: record.target, scope: record.scope, instance: record.instance })), 'ab-btn-danger')], preview));
      }
    }
  }

  function mount() {
    const previousError = document.querySelector('#page-error');
    const toolbar = node('div', undefined, 'toolbar'), search = node('input'), actions = node('div', undefined, 'toolbar-actions');
    search.type = 'search'; search.placeholder = text('search'); search.setAttribute('aria-label', text('search')); search.value = filter;
    search.addEventListener('input', () => { filter = search.value; currentPage = 1; renderList(); });
    toolbar.append(search);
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
      app.replaceChildren(tabs);
    } else app.replaceChildren();
    actions.append(button('refresh', load));
    if (page === 'personas') actions.append(button('new_persona', () => editPersona(), 'ab-btn-primary'));
    if (page === 'mcp') {
      actions.append(
        button('reload', async event => {
          const control = event.currentTarget;
          control.disabled = true;
          try {
            state = await request('POST', 'mcp/reload', {});
            renderList();
          } catch (failure) {
            if (failure?.cleanupError) await load();
            errorAt(document.querySelector('#page-error'), failure);
          } finally {
            control.disabled = false;
          }
        }),
        button('import_clipboard', () => openMCPDialog(null, 'import')),
        button('add_mcp', () => openMCPDialog(null, 'manual'), 'ab-btn-primary'),
      );
    }
    if (page === 'skills') {
      actions.append(
        button('reload', async event => {
          const control = event.currentTarget; control.disabled = true;
          try { state = await request('POST', 'skills/reload', {}); renderList(); } catch (failure) { errorAt(document.querySelector('#page-error'), failure); } finally { control.disabled = false; }
        }),
        button('upload_skill', () => openSkillUpload()),
        button('new_skill', () => openSkillEditor(null, false), 'ab-btn-primary'),
      );
    }
    if (page === 'memory' && (section === 'memory' || section === 'user')) {
      actions.append(button(section === 'user' ? 'new_user_profile' : 'new_memory', () => createMemoryDialog(section), 'ab-btn-primary'));
    }
    if (page === 'tasks') {
      actions.append(button('new_task', () => openTaskDialog(null), 'ab-btn-primary'));
    }
    toolbar.append(actions);
    const error = errorRegion(); error.id = 'page-error';
    if (previousError && !previousError.hidden) { error.textContent = previousError.textContent; error.hidden = false; }
    else if (loadFailure) { errorAt(error, loadFailure); loadFailure = null; }
    const list = node('section', undefined, 'ab-card list'); list.id = 'list';
    const footer = node('footer'); footer.id = 'pagination';
    app.append(toolbar, error, list, footer);
    if (page === 'skills') app.append(node('p', text('skill_hint'), 'muted'));
    if (page === 'mcp') app.append(node('p', text('mcp_hint'), 'muted'));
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
