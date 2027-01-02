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
    'problems', 'memory', 'user', 'scope', 'instance', 'entries',
    'add_entry', 'confirm_delete', 'creator', 'target', 'trigger', 'next_at',
    'created_at', 'close', 'disconnected', 'connected', 'error', 'role',
    'previous_page', 'next_page', 'expand', 'collapse', 'more_entries', 'confirm_remove',
    'add_mcp', 'import_clipboard', 'manual_config', 'clipboard_import', 'transport', 'transport_stdio_desc', 'transport_http_desc', 'transport_sse_desc', 'command',
    'args', 'args_hint', 'url', 'env', 'headers', 'add_pair', 'key_placeholder',
    'value_placeholder', 'secret_keep_placeholder', 'read_clipboard', 'clipboard_placeholder',
    'clipboard_unsupported', 'clipboard_empty', 'parse_invalid', 'detected_servers',
    'fill_manual', 'import_now', 'config_source', 'new_skill', 'upload_skill', 'import_skills', 'import_skills_hint', 'import_directory', 'find', 'select_all', 'select_none', 'empty_imports',
    'user_skill', 'all_adapters', 'component_off', 'skill_body', 'skill_body_hint', 'skill_name_hint', 'archive_file',
    'archive_drop_hint', 'overwrite_existing', 'uploading', 'upload_btn',
    'new_memory', 'new_user_profile', 'scope_memory_hint',
    'scope_user_hint', 'instance_hint', 'new_task', 'edit_task', 'chat_sid_hint', 'search_chats',
    'task_telegram_type_unconfirmed', 'task_target_invalid', 'chat_id', 'thread_id',
    'trigger_cron', 'repeat', 'repeat_daily', 'repeat_weekly', 'repeat_monthly', 'repeat_interval', 'repeat_once', 'repeat_custom', 'weekdays', 'weekdays_label',
    'weekdays_required', 'every_month', 'month_day', 'interval', 'run_at', 'time', 'unit', 'unit_day', 'unit_hour', 'unit_minute', 'unit_second',
    'chat_private', 'chat_group', 'chat_channel', 'all_targets', 'task_name_hint', 'task_id', 'timezone', 'task_prompt',
    'effect_unspecified', 'effect_read', 'effect_write', 'effect_destructive', 'every', 'no_match', 'empty_personas', 'empty_personas_hint', 'empty_mcp', 'empty_skills',
    'empty_memory', 'empty_memory_hint',
    'empty_user', 'empty_user_hint', 'empty_tasks', 'empty_tasks_hint',
    'back_to_files', 'file_not_text', 'file_outside',
    'enabled', 'saved', 'discard_prompt', 'discard', 'keep_editing',
  ];
  let words = {}, state, filter = '', currentPage = 1;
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
    const task = error.key ? `${text('task_id')} ${error.key}` : '';
    region.textContent = [error.message, task, error.code, references].filter(Boolean).join(' · ');
    region.hidden = false;
  }
  async function request(method, path, body) {
    const response = await api.request(method, `/pages/api/${path}`, body);
    if (!response.ok || response.status < 200 || response.status >= 300) {
      const error = new Error(response.data?.description || response.body || `HTTP ${response.status}`);
      error.code = response.data?.code;
      error.references = response.data?.references;
      error.cleanupError = response.data?.cleanup_error;
      error.partial = response.data?.partial;
      error.key = response.data?.key;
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
  const readPage = () => request('GET', page);
  async function load(read = readPage) {
    const previousError = document.querySelector('#page-error');
    if (previousError) previousError.hidden = true;
    app.setAttribute('aria-busy', 'true');
    try {
      setState(await read());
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
  function pagedList(items, size, renderRow, iconName, { action } = {}) {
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
      list.replaceChildren(...matches.slice((current - 1) * size, current * size).map(renderRow));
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
      let saving = false;
      form.addEventListener('submit', async event => {
        event.preventDefault();
        if (saving) return;
        saving = true;
        submit.disabled = true;
        error.hidden = true;
        try {
          await save();
          dialog.close();
          await load();
        } catch (failure) {
          if (failure?.cleanupError || failure?.partial) {
            dialog.close();
            await load();
            const pageErrorEl = document.querySelector('#page-error');
            if (pageErrorEl) errorAt(pageErrorEl, failure);
            return;
          }
          errorAt(error, failure);
          saving = false;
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
  function picker(options, value = '', free = false, lookup) {
    const box = node('div', undefined, 'picker'), input = node('input', undefined, 'ab-input'), list = node('div', undefined, 'picker-list');
    let current, active = -1;
    list.id = `picker-${++pickerCount}`; list.popover = 'manual'; list.setAttribute('role', 'listbox');
    input.type = 'text'; input.autocomplete = 'off'; input.readOnly = !free;
    for (const [name, content] of [['role', 'combobox'], ['aria-expanded', 'false'], ['aria-controls', list.id], ['aria-haspopup', 'listbox']]) input.setAttribute(name, content);

    const opened = () => list.matches(':popover-open');
    const outside = event => { if (event.target !== list) hide(); };
    let revision = 0;
    const hide = () => {
      revision++;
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
    const show = async (query = '') => {
      const version = ++revision;
      if (lookup) {
        list.replaceChildren();
        const isCurrent = () => version === revision && input.isConnected;
        const shown = await lookup(query, isCurrent);
        if (!isCurrent()) return;
        render(shown, query);
        return;
      }
      render(options().filter(([, name]) => name.toLowerCase().includes(query.toLowerCase())), query);
    };
    const render = (shown, query) => {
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
      else if (event.key === 'Escape' && (opened() || lookup)) hide();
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

  function confirmDelete(title, action) {
    const content = node('div');
    const promptLine = node('p');
    promptLine.append(label('confirm_delete'), ` ${title}`);
    content.append(promptLine);
    openDialog(label('delete'), content, action, 'delete', 'ab-btn-danger');
  }
  // 各页共用的记录卡片：图标与标题在上，正文居中，附加信息和操作在底部。
  function card({ iconName, title, badge, subtitle, subtitleClass = 'mono', body = [], meta = [], actions = [], problem = false, open, actionsBelow = false }) {
    const element = node('article', undefined, problem ? 'record problem' : 'record');
    if (open) {
      element.classList.add('clickable');
      element.addEventListener('click', event => { if (!event.target.closest('button, input') && !window.getSelection().toString()) open(); });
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
  function problemText(message) { return node('p', message, 'error secondary'); }

  function setState(next) {
    state = next;
    renderList();
  }
  const view = window[`${page}Page`]({
    dialog, text, node, label, skeleton, icon, button, iconButton, emptyState, errorAt, request, errorRegion,
    load, pagedList, openBrowser, confirmDiscard, openDialog, tip, fieldHead, field, picker,
    markdownField, confirmDelete, card, renderList, problemText, setState,
    asProblem: problem => ({ ...problem, problem: true }),
    setDirty(value) { dirty = value; },
    getState: () => state,
    restartList() { currentPage = 1; renderList(); },
    resetPage() { currentPage = 1; mount(); },
  });

  function renderList() {
    const list = document.querySelector('#list'), footer = document.querySelector('#pagination');
    if (!list) return;
    if (!state) { list.replaceChildren(skeleton(4)); return; }
    list.replaceChildren(); footer.replaceChildren();
    const query = filter.toLocaleLowerCase(), all = view.records(state);
    const records = all.filter(record => JSON.stringify(record).toLocaleLowerCase().includes(query));
    const pages = Math.max(1, Math.ceil(records.length / pageSize));
    currentPage = Math.min(currentPage, pages);
    const visibleRecords = records.slice((currentPage - 1) * pageSize, currentPage * pageSize);
    if (!records.length) {
      list.append(all.length ? emptyState('search', text('no_match')) : view.empty());
    } else {
      list.append(...visibleRecords.map(view.card));
    }
    if (pages > 1) footer.append(pager(currentPage, pages, next => { currentPage = next; renderList(); }));
  }

  function mount() {
    const previousError = document.querySelector('#page-error');
    const toolbar = node('div', undefined, 'toolbar'), search = node('input'), searchBox = node('div', undefined, 'search'), actions = node('div', undefined, 'toolbar-actions');
    search.type = 'search'; search.placeholder = text('search'); search.setAttribute('aria-label', text('search')); search.value = filter;
    search.addEventListener('input', () => { filter = search.value; currentPage = 1; renderList(); });
    searchBox.append(icon('search'), search);
    toolbar.append(searchBox);
    const refreshButton = iconButton('refresh', 'refresh-cw', async () => {
      refreshButton.disabled = true;
      refreshButton.setAttribute('aria-busy', 'true');
      await refresh();
      refreshButton.disabled = false;
      refreshButton.removeAttribute('aria-busy');
    });
    actions.append(refreshButton);
    view.actions(actions, toolbar);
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
