'use strict';
window.tasksPage = ({
  dialog, text, node, label, button, iconButton, emptyState, request, openDialog, fieldHead, field,
  errorRegion, errorAt, picker, confirmDelete, card, getState, restartList,
}) => {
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
  const taskTargets = () => [...new Set((getState()?.tasks ?? []).map(task => task.target.sid).filter(Boolean))];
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
  const intervalUnits = [['day', 86400], ['hour', 3600], ['minute', 60], ['second', 1]];
  const intervalUnit = seconds => intervalUnits.find(([, size]) => seconds % size === 0);
  function formatInterval(seconds) {
    const [unit, size] = intervalUnit(seconds);
    const value = new Intl.NumberFormat(document.documentElement.lang, { style: 'unit', unit, unitDisplay: 'long' }).format(seconds / size);
    return text('every').replace('{value}', value.replace(/(\d)(?=[^\d\s.,])/, '$1 '));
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
    const feedback = errorRegion();
    const target = picker(null, existingTask?.target.sid, true, async (query, isCurrent) => {
      feedback.hidden = true;
      try {
        const page = await window.AlonaBot.taskChats(query);
        if (isCurrent() && (!page.options.length || page.more)) {
          feedback.textContent = text(page.more ? 'search_chats' : 'empty');
          feedback.hidden = false;
        }
        return page.options.map(({ value, label }) => [value, `${label} · ${value}`]);
      } catch (error) {
        if (isCurrent()) errorAt(feedback, error);
        return [];
      }
    });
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
    const seconds = existingTask?.interval_seconds || 3600, [, size] = intervalUnit(seconds);
    const amount = input('number', String(seconds / size));
    const unit = picker(() => intervalUnits.filter(([, value]) => value !== 1 || size === 1)
      .map(([name, value]) => [String(value), text(`unit_${name}`)]), String(size));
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
      amount.min = String(Math.ceil(getState().minimum_interval_seconds / unit.value));
      days.querySelector('input').setCustomValidity(repeat.value === 'weekly' && !checkedDays().length ? text('weekdays_required') : '');
    };
    content.addEventListener('change', sync);
    const schedule = node('div', undefined, 'schedule-grid');
    schedule.append(field('repeat', repeat), ...parts.map(([, row]) => row));
    if (existingTask?.target_problem) content.prepend(taskWarning(existingTask));
    content.append(field('name', name), field('task_prompt', prompt), field('target', target, 'chat_sid_hint'), feedback, schedule);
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
  let targetFilter = '', select, create;
  return {
    records(state) {
      const targets = taskTargets();
      if (!targets.includes(targetFilter)) targetFilter = '';
      select.hidden = targets.length < 2;
      select.value = targetFilter;
      create.disabled = false;
      // 先列最快要运行的，不会再运行的排在最后。
      const tasks = targetFilter ? state.tasks.filter(task => task.target.sid === targetFilter) : state.tasks;
      return tasks.toSorted((a, b) => (Date.parse(a.next_at) || Infinity) - (Date.parse(b.next_at) || Infinity) || 0);
    },
    card: taskCard,
    empty: () => emptyState('calendar-clock', text('empty_tasks'), text('empty_tasks_hint')),
    actions(actions, toolbar) {
      select = picker(() => [['', text('all_targets')], ...taskTargets().map(sid => [sid, describeSID(sid)])]);
      select.input.setAttribute('aria-label', text('target'));
      select.hidden = true;
      select.addEventListener('change', () => { targetFilter = select.value; restartList(); });
      toolbar.append(select);
      create = button('new_task', () => openTaskDialog(null), 'ab-btn-primary', 'plus');
      create.disabled = true;
      actions.append(create);
    },
  };
};
