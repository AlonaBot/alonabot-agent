'use strict';
window.memoryPage = ({
  dialog, text, node, label, button, iconButton, emptyState, errorAt, request, errorRegion, pagedList,
  openBrowser, openDialog, field, confirmDelete, card, renderList, setDirty, resetPage,
}) => {
  let section = 'memory';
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
      if (!active) setDirty(false);
    };
    // 原位编辑一条记忆；value 为空表示新增。
    const editor = (value, save, cancel) => {
      const row = node('div', undefined, 'paged-row memory-editor'), input = node('textarea'), actions = node('div', undefined, 'dialog-inline');
      input.value = value; input.rows = 4; input.setAttribute('aria-label', text('entries'));
      input.addEventListener('input', () => { setDirty(true); });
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
  const memoryTitle = record => record.scope.endsWith(`@${record.instance}`) ? record.scope.slice(0, -record.instance.length - 1) : record.scope;
  // 卡片上每条记忆只占一行，最多三条，完整内容在详情里看。
  function memoryPreview(entries) {
    const list = node('ul', undefined, 'memory-preview');
    for (const entry of entries.slice(0, 3)) list.append(node('li', entry));
    if (entries.length > 3) list.append(node('li', text('more_entries').replace('{count}', entries.length - 3), 'muted'));
    return list;
  }
  const sectionIcons = { memory: 'notebook-pen', user: 'id-card' };
  function memoryCard(record) {
    return card({
      iconName: sectionIcons[section], title: memoryTitle(record), subtitle: record.instance, body: [memoryPreview(record.entries)],
      open: () => showMemory(record),
      actions: [
        iconButton('delete', 'trash-2', () => confirmDelete(record.scope, () => request('DELETE', 'memory', { target: record.target, scope: record.scope, instance: record.instance })), 'danger'),
      ],
    });
  }
  return {
    records: state => state.records.filter(record => record.target === section),
    card: memoryCard,
    empty: () => emptyState(sectionIcons[section], text(`empty_${section}`), text(`empty_${section}_hint`)),
    actions(actions, toolbar) {
      const tabs = node('div', undefined, 'tabs');
      for (const key of ['memory', 'user']) {
        const tab = button(key, () => { section = key; resetPage(); });
        if (section === key) tab.setAttribute('aria-current', 'page');
        tabs.append(tab);
      }
      toolbar.prepend(tabs);
      actions.append(button(section === 'user' ? 'new_user_profile' : 'new_memory', () => createMemoryDialog(section), 'ab-btn-primary', 'plus'));
    },
  };
};
