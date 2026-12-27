function createWeeklySchedule(toggle, editor, days) {
  const weekdays = ['Minggu', 'Senin', 'Selasa', 'Rabu', 'Kamis', 'Jumat', 'Sabtu'];

  function updateScheduleFields() {
    editor.hidden = !toggle.checked;
    for (const row of days.children) {
      const selected = toggle.checked && row.querySelector('input[type=checkbox]').checked;
      for (const clock of row.querySelectorAll('select[data-time-part]')) {
        clock.disabled = !selected;
        clock.required = selected;
      }
    }
  }

  function createScheduleClock(field, label, value) {
    const clock = document.createElement('div');
    clock.className = 'ai-schedule-clock';
    clock.dataset.clock = field;
    clock.setAttribute('role', 'group');
    clock.setAttribute('aria-label', label);
    const [hour = '', minute = ''] = (value || '').split(':');
    for (const [part, count, selected, placeholder, description] of [
      ['hour', 24, hour, 'JJ', 'Jam'],
      ['minute', 60, minute, 'MM', 'Menit']
    ]) {
      if (part === 'minute') {
        const separator = document.createElement('span');
        separator.textContent = ':';
        separator.setAttribute('aria-hidden', 'true');
        clock.append(separator);
      }
      const picker = document.createElement('select');
      picker.dataset.timePart = part;
      picker.setAttribute('aria-label', label + ' · ' + tr(description));
      picker.add(new Option(tr(placeholder), ''));
      for (let index = 0; index < count; index++) picker.add(new Option(String(index).padStart(2, '0')));
      picker.value = selected;
      clock.append(picker);
    }
    return clock;
  }

  function scheduleClockValue(clock) {
    const [hour, minute] = Array.from(clock.querySelectorAll('select'), picker => picker.value);
    return hour && minute ? hour + ':' + minute : '';
  }

  function show(schedule, timezone) {
    const windows = new Map((schedule?.windows || []).map(window => [window.day, window]));
    toggle.checked = schedule?.enabled || false;
    editor.querySelector("[data-schedule-timezone]").textContent = timezone;
    days.replaceChildren(...[1, 2, 3, 4, 5, 6, 0].map(day => {
      const dayWindow = windows.get(day);
      const name = tr(weekdays[day]);
      const row = document.createElement('div');
      row.className = 'ai-schedule-row';
      row.dataset.day = String(day);
      const label = document.createElement('label');
      label.className = 'ai-check';
      const checkbox = document.createElement('input');
      checkbox.type = 'checkbox';
      checkbox.checked = Boolean(dayWindow);
      label.append(checkbox, name);
      row.append(label);
      for (const [field, description] of [['from', 'Jam mulai'], ['to', 'Jam selesai']]) {
        row.append(createScheduleClock(field, tr(description) + ' · ' + name, dayWindow?.[field]));
      }
      return row;
    }));
    updateScheduleFields();
  }

  function read() {
    const windows = [];
    for (const row of days.children) {
      if (!row.querySelector('input[type=checkbox]').checked) continue;
      const from = scheduleClockValue(row.querySelector('[data-clock=from]'));
      const to = scheduleClockValue(row.querySelector('[data-clock=to]'));
      if (from && to) windows.push({day: Number(row.dataset.day), from, to});
    }
    if (toggle.checked && !windows.length) throw new Error(tr('Pilih minimal satu hari untuk jadwal'));
    return {enabled: toggle.checked, windows};
  }

  toggle.addEventListener('change', updateScheduleFields);
  days.addEventListener('change', event => {
    if (event.target.type === 'checkbox') updateScheduleFields();
  });

  return {show, read};
}
