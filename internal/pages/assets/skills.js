'use strict';
window.skillsPage = ({
  dialog, text, node, label, skeleton, icon, button, iconButton, emptyState, errorAt, request, load,
  confirmDiscard, openDialog, tip, field, markdownField, confirmDelete, card, problemText, asProblem,
  setDirty, setState,
}) => {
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

    const clean = () => { setDirty(false); save.disabled = true; };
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
        save.disabled = Boolean(failure.partial);
        if (failure.partial) void load();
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
    pane.addEventListener('input', () => { setDirty(true); save.disabled = false; status.textContent = ''; });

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
      setState(await request('PUT', 'skills/enabled', { name: record.key, enabled: control.checked }));
      [...document.querySelectorAll('.switch')].find(item => item.dataset.name === record.key)?.focus();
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

  function skillCard(record) {
    const remove = title => iconButton('delete', 'trash-2', () => confirmDelete(title, () => request('DELETE', `skills?${new URLSearchParams({ name: record.name ?? '', dir: record.dir_name })}`)), 'danger');
    if (record.problem) return card({
      title: record.path, body: [problemText(record.message)], meta: [], problem: true, actions: record.dir_name ? [remove(record.path)] : [],
    });
    const toggle = node('input', undefined, 'switch');
    toggle.type = 'checkbox'; toggle.checked = record.enabled; toggle.dataset.name = record.key;
    toggle.setAttribute('role', 'switch'); toggle.setAttribute('aria-label', `${text('enabled')} ${record.name}`);
    toggle.addEventListener('change', () => { void setSkillEnabled(record, toggle); });
    const element = card({
      iconName: 'sparkles', title: record.name, badge: toggle, body: [node('p', record.description, 'summary')],
      subtitle: [record.source || text('user_skill'), record.adapters?.join(', ') || text('all_adapters'), record.inactive && text('component_off')].filter(Boolean).join(' · '),
      open: record.source ? undefined : () => { void openSkillFiles(record); }, actionsBelow: true,
      actions: record.source ? [] : [remove(record.name)],
    });
    element.classList.toggle('off', !record.enabled || record.inactive);
    return element;
  }
  return {
    records: state => [...state.skills, ...state.problems.map(asProblem)],
    card: skillCard,
    empty: () => emptyState('sparkles', text('empty_skills')),
    actions(actions) {
      actions.append(
        button('import_skills', () => openSkillImport(), undefined, 'folder'),
        button('upload_skill', () => openSkillUpload(), undefined, 'upload'),
        button('new_skill', () => openNewSkill(), 'ab-btn-primary', 'plus'),
      );
    },
  };
};
