// Agent 页面只通过套件桥读取数据，所有用户内容均作为文本节点呈现。
'use strict';
(() => {
  const page = document.documentElement.dataset.page;
  const app = document.querySelector('#app');
  const dialog = document.querySelector('#dialog');
  const api = window.AlonaBot;
  const keys = [
    'search', 'refresh', 'empty', 'loading', 'new_persona', 'edit', 'delete', 'cancel', 'save',
    'name', 'prompt', 'references', 'sessions', 'reconnect', 'tools', 'hint',
    'problems', 'memory', 'user', 'conversations', 'scope', 'instance', 'entries',
    'add_entry', 'confirm_delete', 'creator', 'target', 'trigger', 'next_at',
    'created_at', 'close', 'disconnected', 'connected', 'error', 'images', 'role',
    'previous_page', 'next_page', 'expand', 'collapse', 'more_entries', 'confirm_remove',
    'kind', 'speaker', 'compaction', 'covered_through', 'compression_truncate', 'compression_summary',
    'add_mcp', 'import_clipboard', 'manual_config', 'clipboard_import', 'transport', 'transport_stdio_desc', 'transport_http_desc', 'transport_sse_desc', 'command',
    'args', 'args_hint', 'url', 'env', 'headers', 'add_pair', 'key_placeholder',
    'value_placeholder', 'secret_keep_placeholder', 'read_clipboard', 'clipboard_placeholder',
    'clipboard_unsupported', 'clipboard_empty', 'parse_invalid', 'detected_servers',
    'fill_manual', 'import_now', 'config_source', 'new_skill', 'upload_skill', 'import_skills', 'import_skills_hint', 'import_directory', 'find', 'select_all', 'select_none', 'empty_imports',
    'skill_body', 'skill_body_hint', 'skill_name_hint', 'archive_file',
    'archive_drop_hint', 'overwrite_existing', 'uploading', 'upload_btn',
    'actions', 'clear', 'confirm_clear_conversation',
    'new_memory', 'new_user_profile', 'scope_memory_hint',
    'scope_user_hint', 'instance_hint', 'new_task', 'edit_task', 'chat_sid_hint',
    'task_telegram_type_unconfirmed', 'task_target_invalid', 'chat_id', 'thread_id',
    'trigger_cron', 'repeat', 'repeat_daily', 'repeat_weekly', 'repeat_monthly', 'repeat_interval', 'repeat_once', 'repeat_custom', 'weekdays', 'weekdays_label',
    'weekdays_required', 'every_month', 'month_day', 'interval', 'run_at', 'time', 'unit', 'unit_day', 'unit_hour', 'unit_minute', 'unit_second',
    'chat_private', 'chat_group', 'chat_channel', 'all_targets', 'task_name_hint', 'task_id', 'timezone', 'task_prompt',
    'tool_calls', 'tool_status_ok', 'tool_status_error', 'tool_status_denied',
    'tool_original_name', 'tool_args', 'tool_result', 'tool_empty_value',
    'effect_unspecified', 'effect_read', 'effect_write', 'effect_destructive', 'every', 'no_match', 'empty_personas', 'empty_personas_hint', 'empty_mcp', 'empty_skills',
    'empty_conversations', 'empty_conversations_hint', 'empty_memory', 'empty_memory_hint',
    'empty_user', 'empty_user_hint', 'empty_tasks', 'empty_tasks_hint',
    'open_files', 'back_to_files', 'file_not_text', 'file_outside',
    'enabled', 'saved', 'discard_prompt', 'discard', 'keep_editing',
  ];
  let words = {}, state, filter = '', currentPage = 1, section = 'conversations', targetFilter = '';
  let localeVersion = 0, loadFailure = null, dirty = false;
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
  // 有未保存的输入时先在弹窗底部确认，避免误点丢失内容。
  function confirmDiscard(proceed) {
    if (!dirty) { proceed(); return; }
    const actions = dialog.querySelector('.dialog-actions'), bar = node('div', undefined, 'discard');
    actions.querySelector('.discard')?.remove();
    const keep = button('keep_editing', () => bar.remove());
    bar.setAttribute('role', 'alert');
    bar.append(label('discard_prompt'), keep, button('discard', () => { bar.remove(); dirty = false; proceed(); }, 'ab-btn-danger'));
    actions.append(bar);
    keep.focus();
  }
  const closeDialog = () => confirmDiscard(() => dialog.close());
  // 弹窗自身带内边距，按坐标区分遮罩和弹窗；从弹窗内拖选到外面松手不算点击遮罩。
  const onBackdrop = event => {
    const box = dialog.getBoundingClientRect();
    return event.target === dialog && (event.clientX < box.left || event.clientX > box.right || event.clientY < box.top || event.clientY > box.bottom);
  };
  let pressedBackdrop = false;
  dialog.addEventListener('pointerdown', event => { pressedBackdrop = onBackdrop(event); });
  dialog.addEventListener('click', event => { if (pressedBackdrop && onBackdrop(event)) closeDialog(); });
  dialog.addEventListener('cancel', event => { if (event.target === dialog) { event.preventDefault(); closeDialog(); } });

  function openDialog(title, content, save, submitKey = 'save', submitClass = 'ab-btn-primary') {
    dirty = false;
    dialog.className = '';
    dialog.replaceChildren();
    const heading = node('h2');
    if (typeof title === 'string') heading.textContent = title; else heading.append(title);
    heading.id = 'dialog-title';
    dialog.append(heading);
    const form = node('form'), error = errorRegion(), actions = node('div', undefined, 'dialog-actions');
    form.append(content, error);
    actions.append(button(save ? 'cancel' : 'close', save ? () => dialog.close() : closeDialog));
    // 没有保存操作的弹窗里，搜索框按回车不能提交表单刷新页面。
    if (!save) form.addEventListener('submit', event => event.preventDefault());
    if (save) {
      form.addEventListener('input', () => { dirty = true; });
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
  // 说明文字默认收起，点问号按钮才显示。
  function tip(key) {
    const trigger = iconButton('hint', 'circle-help', () => {}, 'tip'), bubble = label(key), box = node('span', undefined, 'tip-box');
    bubble.className = 'tip-text'; bubble.popover = 'auto';
    trigger.popoverTargetElement = bubble;
    bubble.addEventListener('beforetoggle', event => {
      if (event.newState !== 'open') return;
      const at = trigger.getBoundingClientRect(), below = at.bottom < innerHeight * 0.7;
      bubble.style.left = `${Math.max(12, Math.min(at.left, innerWidth - 292))}px`;
      bubble.style.top = below ? `${at.bottom + 6}px` : 'auto';
      bubble.style.bottom = below ? 'auto' : `${innerHeight - at.top + 6}px`;
    });
    box.append(trigger, bubble);
    return box;
  }
  // 提示按钮不能放进控件的 label，否则点标题会触发按钮而不是控件。
  function fieldHead(key, hintKey, control) {
    const head = node('div', undefined, 'field-head'), title = node('label');
    title.append(label(key));
    if (control) { control.id ||= `field-${key}`; title.htmlFor = control.id; }
    head.append(title, ...(hintKey ? [tip(hintKey)] : []));
    return head;
  }
  function field(key, control, hintKey) {
    const row = node(hintKey ? 'div' : 'label', undefined, 'field');
    row.append(hintKey ? fieldHead(key, hintKey, control.input ?? control) : label(key), control);
    return row;
  }
  let pickerCount = 0;
  // 选择框：输入框下方展开候选列表，系统自带的下拉框无法统一样式。options 在展开时读取，每项为 [值, 名称]。
  // free 为真时可以填写列表以外的内容，输入时按内容筛选；否则只能从列表中选。
  function picker(options, value = '', free = false) {
    const box = node('div', undefined, 'picker'), input = node('input', undefined, 'ab-input'), list = node('div', undefined, 'picker-list');
    let current, active = -1;
    list.id = `picker-${++pickerCount}`; list.popover = 'manual'; list.setAttribute('role', 'listbox');
    input.type = 'text'; input.autocomplete = 'off'; input.readOnly = !free;
    for (const [name, content] of [['role', 'combobox'], ['aria-expanded', 'false'], ['aria-controls', list.id], ['aria-haspopup', 'listbox']]) input.setAttribute(name, content);

    const opened = () => list.matches(':popover-open');
    const outside = event => { if (event.target !== list) hide(); };
    const hide = () => {
      if (!opened()) return;
      list.hidePopover();
      input.setAttribute('aria-expanded', 'false'); input.removeAttribute('aria-activedescendant');
      document.removeEventListener('scroll', outside, true); window.removeEventListener('resize', hide);
    };
    const mark = index => {
      list.children[active]?.classList.remove('active');
      active = index;
      const item = list.children[index];
      if (!item) { input.removeAttribute('aria-activedescendant'); return; }
      item.classList.add('active'); item.scrollIntoView({ block: 'nearest' });
      input.setAttribute('aria-activedescendant', item.id);
    };
    const choose = next => {
      hide();
      if (next === box.value) return;
      box.value = next;
      for (const type of ['input', 'change']) input.dispatchEvent(new Event(type, { bubbles: true }));
    };
    const show = (query = '') => {
      const shown = options().filter(([, name]) => name.toLowerCase().includes(query.toLowerCase()));
      if (!shown.length) { hide(); return; }
      list.replaceChildren(...shown.map(([key, name], index) => {
        const item = node('div', name, 'picker-option');
        item.id = `${list.id}-${index}`; item.setAttribute('role', 'option'); item.setAttribute('aria-selected', String(key === box.value));
        item.addEventListener('click', () => choose(key));
        return item;
      }));
      if (!opened()) {
        list.showPopover();
        input.setAttribute('aria-expanded', 'true');
        document.addEventListener('scroll', outside, true); window.addEventListener('resize', hide);
      }
      // 下方放不下时改为向上展开。
      const at = input.getBoundingClientRect(), below = innerHeight - at.bottom - 16, above = at.top - 16, up = below < Math.min(list.scrollHeight, 200) && above > below;
      list.style.left = `${at.left}px`; list.style.width = `${at.width}px`;
      list.style.maxHeight = `${Math.min(280, up ? above : below)}px`;
      list.style.top = up ? 'auto' : `${at.bottom + 4}px`; list.style.bottom = up ? `${innerHeight - at.top + 4}px` : 'auto';
      active = -1;
      mark(query ? 0 : shown.findIndex(([key]) => key === box.value));
    };
    // 点选项时焦点留在输入框，也不触发外层 label 再次点击输入框。
    list.addEventListener('mousedown', event => event.preventDefault());
    list.addEventListener('click', event => event.preventDefault());
    input.addEventListener('click', () => { if (opened()) hide(); else show(); });
    input.addEventListener('input', event => { if (free && event.isTrusted) show(input.value); });
    input.addEventListener('blur', hide);
    input.addEventListener('keydown', event => {
      if (event.isComposing) return;
      const last = list.children.length - 1;
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
        if (!opened()) show();
        else mark(event.key === 'ArrowDown' ? Math.min(active + 1, last) : Math.max(active - 1, 0));
      } else if (event.key === ' ' && !free) { if (!opened()) show(); }
      else if (event.key === 'Enter' && opened() && list.children[active]) list.children[active].click();
      else if (event.key === 'Escape' && opened()) hide();
      else return;
      event.preventDefault();
    });
    Object.defineProperty(box, 'value', {
      get: () => free ? input.value : current,
      set(next) { current = next; input.value = free ? next : options().find(([key]) => key === next)?.[1] ?? next; },
    });
    box.input = input; box.value = value;
    box.append(input, icon('chevron-down'), list);
    return box;
  }
  // Markdown 字段；编辑器里有按钮，不能放进 label。放入页面后再切换模式，宽屏同时显示编辑和预览。
  function markdownField(key, value, hintKey) {
    const row = node('div', undefined, 'field'), editor = node('ab-markdown-editor');
    editor.setAttribute('aria-label', text(key));
    editor.value = value;
    row.append(fieldHead(key, hintKey), editor);
    return { row, editor, start() { dialog.classList.add('dialog-wide'); if (matchMedia('(min-width: 768px)').matches) editor.show('split'); } };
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

  // ---- 新建技能、技能文件与压缩包上传弹窗 ----
  function openNewSkill() {
    const content = node('div'), nameInput = node('input', undefined, 'mono'), body = markdownField('skill_body', '', 'skill_body_hint');
    nameInput.type = 'text'; nameInput.required = true; nameInput.placeholder = 'my-custom-skill';
    content.append(field('name', nameInput, 'skill_name_hint'), body.row);
    openDialog(label('new_skill'), content, () => request('POST', 'skills', { name: nameInput.value.trim(), body: body.editor.value }));
    body.start();
  }
  // 列出本机其他工具里还没有导入的技能，选中后建立链接。
  function openSkillImport() {
    const content = node('div', undefined, 'import-skills'), title = node('span', undefined, 'field-head');
    const bar = node('div', undefined, 'import-bar'), search = node('input'), searchBox = node('div', undefined, 'search');
    const list = node('div', undefined, 'import-list'), other = node('div', undefined, 'import-bar'), directory = node('input', undefined, 'mono');
    const selected = new Set();
    let found = [];
    title.append(label('import_skills'), tip('import_skills_hint'));
    search.type = 'search'; search.placeholder = text('search'); search.setAttribute('aria-label', text('search'));
    directory.type = 'text'; directory.placeholder = text('import_directory'); directory.setAttribute('aria-label', text('import_directory'));
    const matches = () => {
      const query = search.value.toLocaleLowerCase();
      return found.filter(item => `${item.name ?? ''} ${item.path}`.toLocaleLowerCase().includes(query));
    };
    const count = () => {
      submit.disabled = !selected.size;
      submit.querySelector('span').textContent = selected.size ? `${text('import_now')} (${selected.size})` : text('import_now');
    };
    const draw = () => {
      const rows = matches().map(item => {
        const row = node('label', undefined, 'import-row'), box = node('input'), copy = node('span');
        box.type = 'checkbox'; box.disabled = Boolean(item.problem); box.checked = selected.has(item.path);
        box.addEventListener('change', () => { if (box.checked) selected.add(item.path); else selected.delete(item.path); count(); });
        copy.append(node('strong', item.name || item.path.split(/[\\/]/).pop()), node('span', item.problem || item.path, 'muted secondary'));
        row.title = item.path;
        row.append(box, copy);
        return row;
      });
      list.replaceChildren(...(rows.length ? rows : [node('p', text(found.length ? 'no_match' : 'empty_imports'), 'muted import-empty')]));
    };
    const mark = on => { for (const item of matches()) if (on && !item.problem) selected.add(item.path); else selected.delete(item.path); draw(); count(); };
    const find = async () => {
      error.hidden = true; list.replaceChildren(skeleton(4));
      try { found = (await request('GET', `skills/import?${new URLSearchParams({ dir: directory.value.trim() })}`)).skills; }
      catch (failure) { found = []; errorAt(error, failure); }
      selected.clear(); draw(); count();
    };
    search.addEventListener('input', draw);
    directory.addEventListener('keydown', event => { if (event.key === 'Enter') { event.preventDefault(); void find(); } });
    search.addEventListener('keydown', event => { if (event.key === 'Enter') event.preventDefault(); });
    // 勾选和搜索不算未保存的内容。
    content.addEventListener('input', event => event.stopPropagation());
    searchBox.append(icon('search'), search);
    bar.append(searchBox, button('select_all', () => mark(true)), button('select_none', () => mark(false)));
    other.append(directory, button('find', () => { void find(); }));
    content.append(bar, list, other);
    openDialog(title, content, () => request('POST', 'skills/import', { paths: [...selected] }), 'import_now');
    dialog.classList.add('dialog-browse', 'dialog-tall');
    const error = dialog.querySelector('form > .error'), submit = dialog.querySelector('[type="submit"]');
    count();
    void find();
  }

  function formatSize(bytes) {
    return bytes < 1024 ? `${bytes} B` : bytes < 1048576 ? `${(bytes / 1024).toFixed(1)} KB` : `${(bytes / 1048576).toFixed(1)} MB`;
  }
  // 文件树：文件夹默认收起，只展开当前文件所在的层级；搜索时平铺显示匹配的完整路径。
  function fileTree(files, choose) {
    const element = node('div', undefined, 'file-tree'), list = node('div', undefined, 'file-list');
    const search = node('input'), searchBox = node('div', undefined, 'search');
    const opened = new Set();
    let current = '';
    const fileRow = (file, name, depth) => {
      const row = node('button', undefined, 'file-row'); row.type = 'button';
      row.style.setProperty('--depth', depth);
      row.title = file.path;
      row.append(icon('file-text'), node('span', name));
      if (file.path === current) row.setAttribute('aria-current', 'true');
      row.addEventListener('click', () => choose(file));
      return row;
    };
    const branch = (prefix, depth) => {
      const folders = new Set(), rows = [];
      for (const file of files) {
        if (!file.path.startsWith(prefix)) continue;
        const rest = file.path.slice(prefix.length), slash = rest.indexOf('/');
        if (slash < 0) rows.push(fileRow(file, rest, depth));
        else folders.add(rest.slice(0, slash));
      }
      const nested = [...folders].flatMap(name => {
        const path = `${prefix}${name}/`, open = opened.has(path);
        const row = node('button', undefined, 'file-row'); row.type = 'button';
        row.style.setProperty('--depth', depth);
        row.setAttribute('aria-expanded', String(open));
        row.append(icon(open ? 'folder-open' : 'folder'), node('span', name));
        row.addEventListener('click', () => {
          if (open) opened.delete(path); else opened.add(path);
          draw();
          [...list.querySelectorAll('[aria-expanded]')].find(item => item.dataset.path === path)?.focus();
        });
        row.dataset.path = path;
        return open ? [row, ...branch(path, depth + 1)] : [row];
      });
      return [...rows, ...nested];
    };
    const draw = () => {
      const query = search.value.toLocaleLowerCase(), scroll = list.scrollTop;
      const rows = query
        ? files.filter(file => file.path.toLocaleLowerCase().includes(query)).map(file => fileRow(file, file.path, 0))
        : branch('', 0);
      list.replaceChildren(...rows);
      if (!rows.length) list.append(node('p', text('no_match'), 'muted secondary'));
      list.scrollTop = scroll;
    };
    search.type = 'search'; search.placeholder = text('search'); search.setAttribute('aria-label', text('search'));
    search.addEventListener('input', draw);
    searchBox.append(icon('search'), search);
    searchBox.hidden = files.length <= 10;
    element.append(searchBox, list);
    return {
      element,
      select(path) {
        current = path;
        for (let at = path.indexOf('/'); at >= 0; at = path.indexOf('/', at + 1)) opened.add(path.slice(0, at + 1));
        draw();
      },
    };
  }
  async function openSkillFiles(record) {
    let name = record.name, current, read;
    const container = node('div', undefined, 'file-manager'), pane = node('section', undefined, 'file-pane');
    const status = node('span', undefined, 'muted secondary file-status'); status.setAttribute('role', 'status');
    openDialog(name, container);
    dialog.classList.add('dialog-browse', 'dialog-tall', 'dialog-files');
    const error = dialog.querySelector('form > .error'), actions = dialog.querySelector('.dialog-actions');
    const save = button('save', () => { void write(); }, 'ab-btn-primary'); save.disabled = true;
    actions.prepend(status); actions.append(save);
    container.append(skeleton(4));

    const clean = () => { dirty = false; save.disabled = true; };
    const query = values => new URLSearchParams({ name, ...values });
    // 显示一个文件；读取期间又选了别的文件时，丢弃先前的结果。
    const show = async file => {
      current = file; read = null;
      clean();
      error.hidden = true; status.textContent = '';
      tree.select(file.path);
      container.classList.add('viewing');
      const head = node('div', undefined, 'file-head'), body = node('div', undefined, 'file-body');
      head.append(
        iconButton('back_to_files', 'chevron-left', () => confirmDiscard(() => container.classList.remove('viewing')), 'file-back'),
        node('span', file.path, 'mono file-path'),
        node('span', file.outside ? '' : formatSize(file.size), 'muted secondary'),
      );
      pane.replaceChildren(head, body);
      const notice = key => body.replaceChildren(node('p', text(key), 'muted file-notice'));
      if (file.outside) { notice('file_outside'); return; }
      body.append(skeleton(5));
      let result;
      try { result = await request('GET', `skills/file?${query({ path: file.path })}`); }
      catch (failure) {
        if (current === file) { body.replaceChildren(); errorAt(error, failure); }
        return;
      }
      if (current !== file) return;
      if (!result.text) { notice('file_not_text'); return; }
      body.replaceChildren();
      // 文本框会把换行统一成 LF，保存时按原文件恢复。
      const newline = result.content.includes('\r\n') ? '\r\n' : '\n', content = result.content.replaceAll('\r\n', '\n');
      const restore = value => value.replaceAll('\n', newline);
      if (!/\.(md|markdown)$/i.test(file.path)) {
        const input = node('textarea', undefined, 'mono file-text');
        input.value = content; input.spellcheck = false; input.setAttribute('aria-label', file.path);
        body.append(input);
        read = () => restore(input.value);
        return;
      }
      const editor = node('ab-markdown-editor');
      editor.setAttribute('aria-label', file.path);
      editor.value = content;
      body.append(editor);
      editor.show('preview');
      read = () => restore(editor.value);
    };
    const write = async () => {
      const file = current, content = read();
      save.disabled = true; error.hidden = true;
      try {
        ({ name } = await request('PUT', 'skills/file', { name, path: file.path, content }));
      } catch (failure) {
        save.disabled = false;
        errorAt(error, failure);
        return;
      }
      // 保存期间继续输入的内容仍算未保存。
      if (current === file && read() === content) clean(); else save.disabled = false;
      file.size = new Blob([content]).size;
      dialog.querySelector('h2').textContent = name;
      status.textContent = text('saved');
      void load();
    };
    pane.addEventListener('input', () => { dirty = true; save.disabled = false; status.textContent = ''; });

    let tree;
    try {
      const { files } = await request('GET', `skills/files?${query({})}`);
      if (!container.isConnected) return;
      tree = fileTree(files, file => { if (file !== current || !container.classList.contains('viewing')) confirmDiscard(() => { void show(file); }); });
      container.replaceChildren(tree.element, pane);
      await show(files.find(file => file.path === 'SKILL.md') ?? files[0]);
      container.classList.remove('viewing');
    } catch (failure) { container.replaceChildren(); errorAt(error, failure); }
  }
  async function setSkillEnabled(record, control) {
    control.disabled = true;
    try {
      state = await request('PUT', 'skills/enabled', { name: record.name, enabled: control.checked });
      renderList();
      [...document.querySelectorAll('.switch')].find(item => item.dataset.name === record.name)?.focus();
    } catch (failure) {
      control.checked = !control.checked; control.disabled = false;
      errorAt(document.querySelector('#page-error'), failure);
    }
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
    const fields = node('div'), name = node('input'), prompt = markdownField('prompt', persona?.prompt || '');
    name.type = 'text'; name.required = true; name.value = persona?.name || '';
    fields.append(field('name', name), prompt.row);
    openDialog(label(persona ? 'edit' : 'new_persona'), fields, () => {
      const payload = { name: name.value.trim(), prompt: prompt.editor.value };
      if (persona) payload.original_name = persona.name;
      return request(persona ? 'PUT' : 'POST', 'personas', payload);
    });
    prompt.start();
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
  const localZone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  // 上海与香港这类名称不同但时刻一致的时区不必标出；半年后再比一次，排除夏令时差异。
  function sameClock(zone) {
    const read = (date, timeZone) => date.toLocaleString('en', { timeZone });
    try {
      return [0, 182].every(days => { const date = new Date(Date.now() + days * 86400_000); return read(date, zone) === read(date, localZone); });
    } catch { return false; } // 浏览器不认识的时区名照原样显示。
  }
  const pad = value => String(value).padStart(2, '0');
  // 2024-01-07 是周日，加上 0–6 得到各星期的本地化名称。
  const weekday = day => new Intl.DateTimeFormat(document.documentElement.lang, { weekday: 'short', timeZone: 'UTC' }).format(Date.UTC(2024, 0, 7 + day));
  // 把 Cron 还原成每天、每周、每月的选项；其余写法返回 null，按原文显示和编辑。
  function readCron(cron = '') {
    const [minute, hour, day, month, days, ...rest] = cron.trim().split(/\s+/);
    if (rest.length || month !== '*' || !/^\d{1,2}$/.test(minute) || !/^\d{1,2}$/.test(hour)) return null;
    const time = `${pad(hour)}:${pad(minute)}`;
    if (days === '*') {
      if (day === '*') return { mode: 'daily', time };
      return /^\d{1,2}$/.test(day) ? { mode: 'monthly', time, day: Number(day) } : null;
    }
    if (day !== '*' || !/^[0-7](-[0-7])?(,[0-7](-[0-7])?)*$/.test(days)) return null;
    const selected = new Set();
    for (const part of days.split(',')) {
      const [from, to = from] = part.split('-').map(Number);
      if (from > to) return null;
      for (let value = from; value <= to; value++) selected.add(value % 7);
    }
    return { mode: 'weekly', time, days: weekOrder.filter(value => selected.has(value)) };
  }
  const weekOrder = [1, 2, 3, 4, 5, 6, 0];
  function describeTrigger(task) {
    if (task.at) return text('repeat_once');
    if (task.interval_seconds) return formatInterval(task.interval_seconds);
    const plan = readCron(task.cron), zone = task.timezone || 'UTC';
    let rule = task.cron;
    if (plan?.mode === 'daily') rule = `${text('repeat_daily')} ${plan.time}`;
    if (plan?.mode === 'monthly') rule = `${text('every_month').replace('{day}', plan.day)} ${plan.time}`;
    if (plan?.mode === 'weekly') {
      const days = plan.days.join() === '1,2,3,4,5' ? text('weekdays') : plan.days.map(weekday).join(document.documentElement.lang.startsWith('zh') ? '、' : ', ');
      rule = `${days} ${plan.time}`;
    }
    return sameClock(zone) ? rule : `${rule} · ${zone}`;
  }
  // 今天和明天用相对说法，跨年时才带年份。
  function formatMoment(value) {
    if (!value) return '—';
    const date = new Date(value), today = new Date(), lang = document.documentElement.lang;
    const distance = Math.round((new Date(date).setHours(0, 0, 0, 0) - new Date(today).setHours(0, 0, 0, 0)) / 86400_000);
    const time = `${pad(date.getHours())}:${pad(date.getMinutes())}`;
    if (distance === 0 || distance === 1) return `${new Intl.RelativeTimeFormat(lang, { numeric: 'auto' }).format(distance, 'day')} ${time}`;
    const year = date.getFullYear() === today.getFullYear() ? {} : { year: 'numeric' };
    return `${new Intl.DateTimeFormat(lang, { month: 'short', day: 'numeric', weekday: 'short', ...year }).format(date)} ${time}`;
  }
  function describeTarget(task) {
    if (task.legacy_target) return `${task.legacy_target.instance} · ${task.legacy_target.chat_id}`;
    return describeSID(task.target.sid);
  }
  function describeSID(sid) {
    const [instance, kind, ...id] = (sid || '—').split(':');
    if (!id.length) return instance;
    const name = ['private', 'group', 'channel'].includes(kind) ? text(`chat_${kind}`) : kind;
    return `${instance} · ${name} ${id.join(':')}`;
  }
  const taskTargets = () => [...new Set(state.tasks.map(task => task.target.sid).filter(Boolean))];
  const taskName = task => task.name || task.prompt.trim().split('\n')[0] || '—';
  function taskWarning(task) {
    const warning = node('div', undefined, 'warning-box');
    if (task.legacy_target) warning.append(legacyTaskAddress(task.legacy_target));
    warning.append(node('div', text(task.target_problem)));
    if (task.target_error) warning.append(node('div', task.target_error, 'secondary'));
    return warning;
  }
  function details(rows) {
    const list = node('dl', undefined, 'details');
    for (const [key, value, className] of rows) list.append(node('dt', text(key)), node('dd', value, className));
    return list;
  }
  function showTask(task) {
    const content = node('div', undefined, 'task-view');
    if (task.target_problem) content.append(taskWarning(task));
    content.append(node('p', task.prompt, 'task-prompt'), details([
      ['trigger', describeTrigger(task)],
      ['next_at', formatMoment(task.next_at)],
      ['target', describeTarget(task)],
      // 管理页创建的任务没有聊天用户。
      ...(task.creator.user && task.creator.user !== 'admin' ? [['creator', `${task.creator.instance} · ${task.creator.user}`]] : []),
      ...(task.created_at ? [['created_at', new Date(task.created_at).toLocaleString()]] : []),
      ['task_id', task.key, 'mono'],
    ]));
    openDialog(taskName(task), content);
    dialog.querySelector('.dialog-actions').append(button('edit', () => openTaskDialog(task), 'ab-btn-primary'));
  }
  function openTaskDialog(existingTask) {
    const content = node('div');
    const input = (type, value = '', className = 'ab-input') => {
      const control = node('input', undefined, className);
      control.type = type; control.value = value;
      return control;
    };

    // 含多个控件的字段不能整体放进一个 label。
    const group = (key, control) => {
      const row = node('div', undefined, 'field');
      row.append(fieldHead(key), control);
      control.setAttribute('role', 'group'); control.setAttribute('aria-label', text(key));
      return row;
    };

    const name = input('text', existingTask?.name);
    name.placeholder = text('task_name_hint');
    const prompt = node('textarea');
    prompt.rows = 4; prompt.required = true; prompt.value = existingTask?.prompt || '';
    const target = picker(() => taskTargets().map(sid => [sid, sid]), existingTask?.target.sid, true);
    target.input.required = true; target.input.placeholder = 'tg1:private:123456';

    // 1. 按原规则填好对应选项，没有用到的选项保留常用默认值。
    const plan = readCron(existingTask?.cron);
    const mode = existingTask?.at ? 'once' : existingTask?.interval_seconds ? 'interval' : existingTask && !plan ? 'custom' : plan?.mode ?? 'daily';
    const repeat = picker(() => ['daily', 'weekly', 'monthly', 'interval', 'once', 'custom'].map(key => [key, text(`repeat_${key}`)]), mode);
    const time = input('time', plan?.time ?? '09:00');
    const day = input('number', String(plan?.day ?? 1));
    day.min = '1'; day.max = '31';
    const days = node('div', undefined, 'weekdays');
    for (const value of weekOrder) {
      const choice = node('label'), box = input('checkbox', String(value), '');
      box.checked = plan?.days ? plan.days.includes(value) : value === 1;
      choice.append(box, node('span', weekday(value)));
      days.append(choice);
    }
    const units = [['86400', 'unit_day'], ['3600', 'unit_hour'], ['60', 'unit_minute'], ['1', 'unit_second']];
    const seconds = existingTask?.interval_seconds || 3600, size = units.find(([value]) => seconds % value === 0)[0];
    const amount = input('number', String(seconds / size)), unit = picker(() => units.filter(([value]) => value !== '1' || size === '1').map(([value, key]) => [value, text(key)]), size);
    const every = node('div', undefined, 'field-pair');
    unit.input.setAttribute('aria-label', text('unit'));
    every.append(amount, unit);
    const local = value => `${value.getFullYear()}-${pad(value.getMonth() + 1)}-${pad(value.getDate())}T${pad(value.getHours())}:${pad(value.getMinutes())}`;
    const initialMoment = local(existingTask?.at ? new Date(existingTask.at) : new Date(Date.now() + 3600_000));
    const moment = input('datetime-local', initialMoment);
    const cron = input('text', existingTask?.cron, 'ab-input mono');
    cron.placeholder = '0 9 * * 1-5';
    // Core 对没有写时区的 Cron 使用 UTC。
    const zone = picker(() => ['UTC', ...Intl.supportedValuesOf('timeZone')].map(name => [name, name]), existingTask?.cron ? existingTask.timezone || 'UTC' : localZone, true);

    // 2. 只显示并校验当前重复方式用到的字段。
    const parts = [
      [['monthly'], field('month_day', day), day], [['interval'], group('interval', every), amount],
      [['once'], field('run_at', moment), moment], [['custom'], field('trigger_cron', cron), cron],
      [['daily', 'weekly', 'monthly'], field('time', time), time],
      [['weekly'], group('weekdays_label', days), days], [['daily', 'weekly', 'monthly', 'custom'], field('timezone', zone), zone.input],
    ];
    const checkedDays = () => [...days.querySelectorAll('input:checked')].map(box => Number(box.value));
    const sync = () => {
      for (const [modes, row, control] of parts) {
        row.hidden = !modes.includes(repeat.value);
        control.required = !row.hidden;
        for (const element of row.querySelectorAll('input')) element.disabled = row.hidden;
      }
      amount.min = String(Math.ceil(60 / unit.value));
      days.querySelector('input').setCustomValidity(repeat.value === 'weekly' && !checkedDays().length ? text('weekdays_required') : '');
    };
    content.addEventListener('change', sync);
    const schedule = node('div', undefined, 'schedule-grid');
    schedule.append(field('repeat', repeat), ...parts.map(([, row]) => row));
    if (existingTask?.target_problem) content.prepend(taskWarning(existingTask));
    content.append(field('name', name), field('task_prompt', prompt), field('target', target, 'chat_sid_hint'), schedule);
    sync();

    openDialog(label(existingTask ? 'edit_task' : 'new_task'), content, () => {
      const payload = { name: name.value.trim(), sid: target.value.trim(), prompt: prompt.value.trim() };
      if (existingTask) payload.key = existingTask.key;
      const [hour, minute] = time.value.split(':').map(Number);
      switch (repeat.value) {
        case 'interval': payload.interval_seconds = Number(amount.value) * Number(unit.value); break;
        // 时间没有改动时保留原值中的秒。
        case 'once': payload.at = existingTask?.at && moment.value === initialMoment ? existingTask.at : new Date(moment.value).toISOString(); break;
        case 'custom': payload.cron = cron.value.trim(); break;
        case 'weekly': payload.cron = `${minute} ${hour} * * ${checkedDays().sort().join(',')}`; break;
        case 'monthly': payload.cron = `${minute} ${hour} ${day.value} * *`; break;
        default: payload.cron = `${minute} ${hour} * * *`;
      }
      if (payload.cron) payload.timezone = zone.value.trim();
      return request(existingTask ? 'PUT' : 'POST', 'tasks', payload);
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
      if (!active) dirty = false;
    };
    // 原位编辑一条记忆；value 为空表示新增。
    const editor = (value, save, cancel) => {
      const row = node('div', undefined, 'paged-row memory-editor'), input = node('textarea'), actions = node('div', undefined, 'dialog-inline');
      input.value = value; input.rows = 4; input.setAttribute('aria-label', text('entries'));
      input.addEventListener('input', () => { dirty = true; });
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
  function card({ iconName, title, badge, subtitle, subtitleClass = 'mono', body = [], meta = [], actions = [], problem = false, open, actionsBelow = false }) {
    const element = node('article', undefined, problem ? 'record problem' : 'record');
    if (open) {
      element.classList.add('clickable');
      element.addEventListener('click', event => { if (!event.target.closest('button') && !window.getSelection().toString()) open(); });
    }
    const head = node('div', undefined, 'record-head'), tile = node('span', undefined, 'icon-tile'), identity = node('div', undefined, 'identity');
    tile.append(icon(problem ? 'triangle-alert' : iconName));
    const heading = node('strong'); heading.title = title;
    if (open) {
      // 点卡片任意位置都能打开，键盘从标题打开。
      heading.tabIndex = 0; heading.setAttribute('role', 'button');
      heading.addEventListener('keydown', event => { if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); open(); } });
    }
    // 会话 ID 和路径优先在分隔符后换行。
    for (const part of title.split(/(?<=[:@#/])/)) heading.append(part, node('wbr'));
    identity.append(heading);
    if (subtitle) { const line = node('div', subtitle, `muted secondary ${subtitleClass}`); line.title = subtitle; identity.append(line); }
    head.append(tile, identity);
    if (badge) head.append(badge);
    element.append(head, ...body);
    if ((open && !actionsBelow) || (!body.length && !meta.length && actions.length)) {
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
      // 先列最快要运行的，不会再运行的排在最后。
      case 'tasks': return state.tasks.toSorted((a, b) => (Date.parse(a.next_at) || Infinity) - (Date.parse(b.next_at) || Infinity) || 0);
      default:
        if (section === 'conversations') return state.conversations;
        return state.records.filter(record => record.target === section);
    }
  }

  function formatInterval(seconds) {
    const [unit, size] = [['day', 86400], ['hour', 3600], ['minute', 60], ['second', 1]].find(([, size]) => seconds % size === 0);
    const value = new Intl.NumberFormat(document.documentElement.lang, { style: 'unit', unit, unitDisplay: 'long' }).format(seconds / size);
    return text('every').replace('{value}', value.replace(/(\d)(?=[^\d\s.,])/, '$1 '));
  }
  function taskCard(task) {
    const body = [];
    if (task.target_problem) body.push(taskWarning(task));
    // 没有名称时标题已经是内容的开头。
    if (task.name || task.prompt.trim().includes('\n')) body.push(node('p', task.prompt, 'summary'));
    return card({
      iconName: 'calendar-clock', title: taskName(task), subtitle: describeTrigger(task), subtitleClass: '',
      body, meta: [details([['next_at', formatMoment(task.next_at)], ['target', describeTarget(task)]])], actionsBelow: true,
      open: () => showTask(task),
      actions: [
        iconButton('edit', 'pencil', () => openTaskDialog(task)),
        iconButton('delete', 'trash-2', () => confirmDelete(taskName(task), () => request('DELETE', `tasks?${new URLSearchParams({ key: task.key })}`)), 'danger'),
      ],
    });
  }
  // 当前页面没有任何记录时的图标、标题和说明。
  function emptyPage() {
    switch (page) {
      case 'personas': return emptyState('user-round', text('empty_personas'), text('empty_personas_hint'));
      case 'mcp': return emptyState('plug', text('empty_mcp'));
      case 'skills': return emptyState('sparkles', text('empty_skills'));
      case 'tasks': return emptyState('calendar-clock', text('empty_tasks'), text('empty_tasks_hint'));
      default: return emptyState(sectionIcons[section], text(`empty_${section}`), text(`empty_${section}_hint`));
    }
  }

  function renderList() {
    const list = document.querySelector('#list'), footer = document.querySelector('#pagination');
    if (!list) return;
    if (!state) { list.replaceChildren(skeleton(4)); return; }
    list.replaceChildren(); footer.replaceChildren();
    const targets = page === 'tasks' ? taskTargets() : [];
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
    if (pages > 1) footer.append(pager(currentPage, pages, next => { currentPage = next; renderList(); }));
    if (page === 'tasks') {
      const select = document.querySelector('#target-filter');
      select.hidden = targets.length < 2;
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
        iconButton('clear', 'eraser', () => confirmDelete(record.key, () => request('DELETE', `conversation?${new URLSearchParams({ key: record.key })}`), { promptKey: 'confirm_clear_conversation', submitKey: 'clear' }), 'danger'),
      ],
    });
    return card({
      iconName: sectionIcons[section], title: memoryTitle(record), subtitle: record.instance, body: [memoryPreview(record.entries)],
      open: () => showMemory(record),
      actions: [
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
    const remove = title => iconButton('delete', 'trash-2', () => confirmDelete(title, () => request('DELETE', `skills?${new URLSearchParams({ name: record.name ?? '', dir: record.dir_name })}`)), 'danger');
    if (record.problem) return card({
      title: record.path, body: [problemText(record.message)], meta: [], problem: true, actions: record.dir_name ? [remove(record.path)] : [],
    });
    const toggle = node('input', undefined, 'switch');
    toggle.type = 'checkbox'; toggle.checked = record.enabled; toggle.dataset.name = record.name;
    toggle.setAttribute('role', 'switch'); toggle.setAttribute('aria-label', `${text('enabled')} ${record.name}`);
    toggle.addEventListener('change', () => { void setSkillEnabled(record, toggle); });
    const element = card({
      iconName: 'sparkles', title: record.name, badge: toggle, body: [node('p', record.description, 'summary')],
      meta: [],
      actions: [iconButton('open_files', 'folder-open', () => { void openSkillFiles(record); }), remove(record.name)],
    });
    element.classList.toggle('off', !record.enabled);
    return element;
  }

  function mount() {
    const previousError = document.querySelector('#page-error');
    const toolbar = node('div', undefined, 'toolbar'), search = node('input'), searchBox = node('div', undefined, 'search'), actions = node('div', undefined, 'toolbar-actions');
    search.type = 'search'; search.placeholder = text('search'); search.setAttribute('aria-label', text('search')); search.value = filter;
    search.addEventListener('input', () => { filter = search.value; currentPage = 1; renderList(); });
    searchBox.append(icon('search'), search);
    toolbar.append(searchBox);
    if (page === 'tasks') {
      const select = picker(() => [['', text('all_targets')], ...(state ? taskTargets() : []).map(sid => [sid, describeSID(sid)])]);
      select.id = 'target-filter'; select.input.setAttribute('aria-label', text('target'));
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
        button('import_skills', () => openSkillImport(), undefined, 'folder'),
        button('upload_skill', () => openSkillUpload(), undefined, 'upload'),
        button('new_skill', () => openNewSkill(), 'ab-btn-primary', 'plus'),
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
