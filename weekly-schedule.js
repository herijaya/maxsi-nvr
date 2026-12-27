function createWeeklySchedule(toggle, editor, days) {
  const weekdays = ['Minggu', 'Senin', 'Selasa', 'Rabu', 'Kamis', 'Jumat', 'Sabtu'];

  function updateScheduleFields() {
    editor.hidden = !toggle.checked;
    for (const row of days.children) {
      const selected = toggle.checked && row.querySelector('input[type=checkbox]').checked;
      for (const clock of row.querySelectorAll('[data-clock]')) {
        clock.disabled = !selected;
        clock.required = selected;
        validateClock(clock);
      }
    }
  }

  function normalizeClock(value) {
    const time = value.trim();
    if (!/^(?:[01]\d|2[0-3]):?[0-5]\d$/.test(time)) return '';
    return time.length === 4 ? time.slice(0, 2) + ':' + time.slice(2) : time;
  }

  function validateClock(clock, showError = false) {
    const time = normalizeClock(clock.value);
    const message = !clock.disabled && !time
      ? tr('Masukkan jam 24 jam, misalnya 08:30 atau 0830.')
      : '';
    clock.setCustomValidity(message);
    const error = clock.nextElementSibling;
    error.textContent = showError ? message : '';
    if (showError && message) clock.setAttribute('aria-invalid', 'true');
    else clock.removeAttribute('aria-invalid');
    return time;
  }

  function createScheduleClock(field, label, value, day) {
    const wrapper = document.createElement('div');
    wrapper.className = 'ai-schedule-clock';
    const clock = document.createElement('input');
    clock.type = 'text';
    clock.inputMode = 'numeric';
    clock.autocomplete = 'off';
    clock.spellcheck = false;
    clock.dataset.clock = field;
    clock.placeholder = tr('JJ') + ':MM';
    clock.value = value || '';
    clock.setAttribute('aria-label', label);
    const error = document.createElement('span');
    error.id = editor.id + '-' + day + '-' + field + '-error';
    error.className = 'schedule-clock-error';
    error.setAttribute('aria-live', 'polite');
    clock.setAttribute('aria-describedby', error.id);
    wrapper.append(clock, error);
    clock.addEventListener('input', () => validateClock(clock, clock.hasAttribute('aria-invalid')));
    clock.addEventListener('blur', () => {
      const time = validateClock(clock, true);
      if (time) clock.value = time;
    });
    clock.addEventListener('invalid', () => validateClock(clock, true));
    return wrapper;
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
        row.append(createScheduleClock(field, tr(description) + ' · ' + name, dayWindow?.[field], day));
      }
      return row;
    }));
    updateScheduleFields();
  }

  function read() {
    const windows = [];
    for (const row of days.children) {
      if (!row.querySelector('input[type=checkbox]').checked) continue;
      const start = row.querySelector('[data-clock=from]');
      const end = row.querySelector('[data-clock=to]');
      const from = validateClock(start, true);
      const to = validateClock(end, true);
      if (toggle.checked && (!from || !to)) throw new Error((!from ? start : end).validationMessage);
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
