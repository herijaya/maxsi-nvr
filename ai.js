(() => {
  const panel = document.querySelector('#ai-panel');
  const historyPanel = document.querySelector('#detection-history-panel');
  const systemToggle = document.querySelector('#ai-system-toggle');
  const systemError = document.querySelector('#ai-system-error');
  const runtimeForm = document.querySelector('#ai-runtime-form');
  const modelForm = document.querySelector('#ai-model-form');
  const cameraDialog = document.querySelector('#ai-camera-dialog');
  const cameraName = document.querySelector('#ai-camera-name');
  const cameraForm = document.querySelector('#ai-camera-form');
  const cameraSave = document.querySelector('#ai-camera-save');
  const cameraClose = document.querySelector('#ai-camera-close');
  const cameraFeedback = document.querySelector('#ai-camera-feedback');
  const openButton = document.querySelector('#ai-open-camera');
  const cameraOptions = document.querySelector('#ai-camera-options');
  const cameraSelect = document.querySelector('#ai-camera');
  const cameraStatus = document.querySelector('#ai-camera-status');
  const customStorage = document.querySelector('#ai-custom-storage');
  const scheduleToggle = cameraForm.elements.schedule_enabled;
  const scheduleEditor = document.querySelector('#ai-schedule-editor');
  const scheduleDays = document.querySelector('#ai-schedule-days');
  const storagePreview = document.querySelector('#ai-storage-preview');
  const modelStatus = document.querySelector('#ai-model-status');
  const mqttStatus = document.querySelector('#ai-mqtt-status');
  const feedback = document.querySelector('#ai-feedback');
  const snapshot = document.querySelector('#ai-snapshot');
  const names = {auto: tr('Otomatis'), cpu: 'CPU', openvino: 'Intel OpenVINO', cuda: 'NVIDIA CUDA', tensorrt: 'NVIDIA TensorRT'};
  const weekdays = ['Minggu', 'Senin', 'Selasa', 'Rabu', 'Kamis', 'Jumat', 'Sabtu'];
  const date = new Intl.DateTimeFormat(uiLanguage, {dateStyle: 'medium', timeStyle: 'medium'});
  let config;
  let cameraID = "";
  let editorRequest;
  let applying = false;
  let systemSaving = false;
  let systemRevision = 0;
  let folderRequest;
  let folderKey = "";

  async function request(path, options) {
    const response = await fetch(path, options);
    if (response.status === 401) {
      location.reload();
      throw new Error(tr('Silakan masuk kembali'));
    }
    const result = await response.json().catch(() => ({}));
    if (!response.ok) throw new Error(tr(result.error) || tr('Permintaan deteksi gagal'));
    return result;
  }

  function notify(message, error = false, target = feedback) {
    target.textContent = message;
    target.hidden = !message;
    target.dataset.error = String(error);
  }

  function currentCamera() {
    return config?.cameras.find(camera => camera.id === cameraID);
  }

  async function suggestFolders() {
    const fields = cameraForm.elements;
    const list = document.querySelector('#ai-folders');
    const disk = fields.disk.value;
    const folder = fields.folder.value;
    const parent = folder.slice(0, Math.max(0, folder.lastIndexOf('/')));
    const key = JSON.stringify([disk, parent]);
    if (key === folderKey) return;
    folderKey = key;
    folderRequest?.abort();
    list.replaceChildren();
    if (!disk) return;
    folderRequest = new AbortController();
    try {
      const folders = await request('/api/storage/' + encodeURIComponent(disk) + '/folders?parent='
        + encodeURIComponent(parent), {signal: folderRequest.signal});
      if (key === folderKey) list.replaceChildren(...folders.slice(0, 150).map(name => new Option(name)));
    } catch {
      // The entered path can still be created when saving.
    }
  }

  function updateStorageFields() {
    const fields = cameraForm.elements;
    const camera = currentCamera();
    const custom = fields.storage_mode.value === 'custom';
    customStorage.hidden = !custom;
    fields.disk.disabled = fields.folder.disabled = !custom;
    fields.disk.required = fields.folder.required = custom && fields.enabled.checked;
    fields.days.required = fields.enabled.checked;
    storagePreview.textContent = camera
      ? (custom ? tr('Subfolder snapshot · ') + camera.folder_name : camera.camera_path)
      : '';
    if (custom) suggestFolders();
  }

  function updateScheduleFields() {
    scheduleEditor.hidden = !scheduleToggle.checked;
    for (const row of scheduleDays.children) {
      const selected = scheduleToggle.checked && row.querySelector('input[type=checkbox]').checked;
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

  function showSchedule(schedule) {
    const windows = new Map((schedule?.windows || []).map(window => [window.day, window]));
    scheduleToggle.checked = schedule?.enabled || false;
    document.querySelector('#ai-schedule-timezone').textContent = config.timezone;
    scheduleDays.replaceChildren(...[1, 2, 3, 4, 5, 6, 0].map(day => {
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

  function readSchedule() {
    const windows = [];
    for (const row of scheduleDays.children) {
      if (!row.querySelector('input[type=checkbox]').checked) continue;
      const from = scheduleClockValue(row.querySelector('[data-clock=from]'));
      const to = scheduleClockValue(row.querySelector('[data-clock=to]'));
      if (from && to) windows.push({day: Number(row.dataset.day), from, to});
    }
    if (scheduleToggle.checked && !windows.length) throw new Error(tr('Pilih minimal satu hari untuk jadwal deteksi'));
    return {enabled: scheduleToggle.checked, windows};
  }

  scheduleToggle.addEventListener('change', updateScheduleFields);
  scheduleDays.addEventListener('change', event => {
    if (event.target.type === 'checkbox') updateScheduleFields();
  });

  function showCamera() {
    const camera = currentCamera();
    cameraOptions.disabled = !camera;
    cameraSave.disabled = !camera;
    cameraName.textContent = camera?.label || '';
    cameraStatus.textContent = tr(camera?.status) || '';
    if (!camera) {
      storagePreview.textContent = '';
      return;
    }
    const settings = camera.config;
    const fields = cameraForm.elements;
    fields.enabled.checked = settings.enabled;
    showSchedule(settings.schedule);
    fields.storage_mode.value = settings.storage_mode;
    fields.disk.replaceChildren(new Option(tr('Pilih disk'), ''), ...config.disks.map(disk => {
      const option = new Option(disk.mounted ? disk.name : disk.name + tr(' (tidak terpasang)'), disk.name);
      option.disabled = !disk.mounted;
      return option;
    }));
    if (settings.disk && !config.disks.some(disk => disk.name === settings.disk)) {
      fields.disk.add(new Option(settings.disk + tr(' (tidak tersedia)'), settings.disk));
    }
    fields.disk.value = settings.disk;
    fields.folder.value = settings.folder;
    fields.days.value = settings.days || '';
    updateStorageFields();
    const classes = settings.classes || [0];
    document.querySelector('#ai-classes').replaceChildren(...Object.entries(config.classes).map(([id, name]) => {
      const item = document.createElement('label');
      const input = document.createElement('input');
      input.type = 'checkbox';
      input.name = 'object';
      input.value = id;
      input.checked = classes.includes(Number(id));
      item.className = 'ai-check';
      item.append(input, tr(name));
      return item;
    }));
  }

  function renderSystem() {
    if (!config) return;
    const enabled = !config.settings.paused;
    systemToggle.setAttribute('aria-checked', String(enabled));
    systemToggle.querySelector('.switch-value').textContent = enabled ? 'ON' : 'OFF';
    systemToggle.disabled = systemSaving;
    modelStatus.textContent = !enabled ? tr('Sistem AI dimatikan')
      : !config.model_ready ? tr('Model belum diunggah')
      : config.provider ? tr('Runtime aktif · ') + (names[config.provider] || config.provider)
      : tr('Model siap · Runtime menunggu gerakan');
  }

  async function loadConfig(full, options) {
    const revision = systemRevision;
    const next = await request('/api/ai/config', options);
    if (revision !== systemRevision) return;
    config = next;
    renderSystem();
    mqttStatus.textContent = tr(config.mqtt_status) || '';
    mqttStatus.hidden = !config.mqtt_status;
    if (!full) {
      if (cameraDialog.open && !cameraOptions.disabled) cameraStatus.textContent = tr(currentCamera()?.status) || '';
      return;
    }
    const fields = runtimeForm.elements;
    fields.backend.replaceChildren(...config.backends.map(backend => new Option(names[backend], backend)));
    const savedBackend = config.settings.backend;
    if (!config.backends.includes(savedBackend)) {
      fields.backend.add(new Option((names[savedBackend] || savedBackend) + tr(' (tidak terpasang)'), savedBackend));
    }
    fields.backend.value = savedBackend;
    fields.mqtt_enabled.checked = config.settings.mqtt.enabled;
    fields.broker.value = config.settings.mqtt.broker;
    fields.prefix.value = config.settings.mqtt.prefix;
    fields.username.value = config.settings.mqtt.username;
    fields.password.value = '';
    fields.password.placeholder = config.mqtt_password_set ? tr('Tersimpan') : '';
    const selected = cameraSelect.value;
    cameraSelect.replaceChildren(...config.cameras.map(camera => new Option(camera.label, camera.id)));
    if (!config.cameras.length) cameraSelect.add(new Option(tr('Belum ada kamera'), ''));
    if (config.cameras.some(camera => camera.id === selected)) cameraSelect.value = selected;
    cameraSelect.disabled = openButton.disabled = !config.cameras.length;
  }

  async function openCamera(id, label) {
    if (!id || cameraDialog.open) return;
    cameraID = id;
    cameraName.textContent = label || '';
    cameraStatus.textContent = tr('Memuat pengaturan…');
    cameraOptions.hidden = true;
    cameraOptions.disabled = cameraSave.disabled = true;
    notify('', false, cameraFeedback);
    cameraDialog.showModal();
    const editor = new AbortController();
    editorRequest = editor;
    try {
      await loadConfig(false, {signal: editor.signal});
      if (editor.signal.aborted || !cameraDialog.open) return;
      if (!currentCamera()) throw new Error(tr('Kamera tidak ditemukan'));
      showCamera();
      cameraOptions.hidden = false;
    } catch (error) {
      if (!editor.signal.aborted) {
        cameraStatus.textContent = '';
        notify(error.message, true, cameraFeedback);
      }
    }
  }

  function submit(form, callback) {
    form.addEventListener('submit', async event => {
      event.preventDefault();
      if (applying) return;
      applying = true;
      const camera = form === cameraForm;
      const target = camera ? cameraFeedback : feedback;
      const submitButton = event.submitter || form.querySelector('button[type=submit]');
      submitButton.disabled = true;
      if (camera) cameraClose.disabled = true;
      notify(tr('Menyimpan…'), false, target);
      try {
        await callback();
        await loadConfig(!camera);
        notify(tr('Tersimpan'), false, target);
      } catch (error) {
        notify(error.message, true, target);
      } finally {
        applying = false;
        submitButton.disabled = false;
        if (camera) cameraClose.disabled = false;
      }
    });
  }

  const patch = (path, body) => request(path, {
    method: 'PATCH',
    headers: {'Content-Type': 'application/json', 'X-CCTV-Token': token},
    body: JSON.stringify(body)
  });

  systemToggle.addEventListener('click', async () => {
    if (!config || systemSaving || applying) return;
    systemSaving = true;
    systemToggle.disabled = true;
    notify('', false, systemError);
    try {
      const result = await patch('/api/ai/system', {enabled: config.settings.paused});
      systemRevision++;
      config.settings.paused = !result.enabled;
      await loadConfig(false).catch(() => {});
      for (const camera of config.cameras) {
        document.dispatchEvent(new CustomEvent('ai-camera-saved', {
          detail: {id: camera.id, enabled: result.enabled && camera.active}
        }));
      }
    } catch (error) {
      notify(error.message, true, systemError);
    } finally {
      systemSaving = false;
      renderSystem();
    }
  });

  submit(runtimeForm, () => {
    const fields = runtimeForm.elements;
    return patch('/api/ai/config', {
      backend: fields.backend.value,
      mqtt: {enabled: fields.mqtt_enabled.checked, broker: fields.broker.value.trim(), prefix: fields.prefix.value.trim(),
        username: fields.username.value, password: fields.password.value}
    });
  });
  submit(modelForm, async () => {
    const file = modelForm.elements.model.files[0];
    if (file.size > 64 * 1024 * 1024) throw new Error(tr('Ukuran maksimum model 64 MiB'));
    await request('/api/ai/model', {
      method: 'POST', headers: {'Content-Type': 'application/octet-stream', 'X-CCTV-Token': token}, body: file
    });
    modelForm.reset();
  });
  submit(cameraForm, async () => {
    const fields = cameraForm.elements;
    const classes = [...cameraForm.querySelectorAll('input[name=object]:checked')].map(item => Number(item.value));
    if (!classes.length) throw new Error(tr('Pilih minimal satu objek'));
    const id = cameraID;
    const enabled = fields.enabled.checked;
    const result = await patch('/api/ai/cameras/' + encodeURIComponent(id), {
      enabled, storage_mode: fields.storage_mode.value,
      disk: fields.disk.value, folder: fields.folder.value.trim(),
      days: Number(fields.days.value), classes, schedule: readSchedule()
    });
    document.dispatchEvent(new CustomEvent('ai-camera-saved', {detail: {id, enabled: result.active}}));
  });
  openButton.addEventListener('click', () => openCamera(cameraSelect.value, cameraSelect.selectedOptions[0]?.text));
  document.addEventListener('ai-camera-request', ({detail: camera}) => openCamera(camera.id, camera.label));
  cameraClose.addEventListener('click', () => cameraDialog.close());
  cameraDialog.addEventListener('cancel', event => {
    if (cameraClose.disabled) event.preventDefault();
  });
  cameraDialog.addEventListener('close', () => {
    editorRequest?.abort();
    cameraID = '';
  });
  cameraForm.elements.disk.addEventListener('change', suggestFolders);
  cameraForm.elements.folder.addEventListener('input', suggestFolders);
  cameraForm.elements.enabled.addEventListener('change', updateStorageFields);
  cameraForm.elements.storage_mode.addEventListener('change', updateStorageFields);

  function createHistory(container) {
    const controls = document.createElement('div');
    controls.className = 'ai-history-controls';
    const refresh = document.createElement('button');
    refresh.type = 'button';
    refresh.textContent = tr('Muat ulang riwayat');
    const more = document.createElement('button');
    more.type = 'button';
    more.textContent = tr('Lihat lebih banyak');
    more.hidden = true;
    const status = document.createElement('p');
    status.setAttribute('role', 'status');
    const grid = document.createElement('div');
    grid.className = 'ai-events';
    controls.append(refresh, more);
    container.append(controls, status, grid);
    let cursor, generation = 0;

    async function load(append = false) {
      const id = ++generation;
      more.disabled = true;
      status.textContent = tr('Memuat riwayat…');
      const query = append && cursor ? '?before=' + cursor.timestamp + '&before_id=' + encodeURIComponent(cursor.id) : '';
      try {
        const data = await request('/api/ai/events' + query);
        if (id !== generation) return;
        if (!append) grid.replaceChildren();
        for (const event of data.events) {
          const button = document.createElement('button');
          const image = document.createElement('img');
          image.src = event.snapshot;
          image.alt = '';
          image.loading = 'lazy';
          const label = document.createElement('strong');
          label.textContent = tr(event.object) + ' · ' + event.camera;
          const when = document.createElement('span');
          when.textContent = date.format(event.timestamp * 1000);
          button.append(image, label, when);
          button.addEventListener('click', () => {
            snapshot.querySelector('h2').textContent = label.textContent;
            const large = snapshot.querySelector('img');
            large.src = event.snapshot;
            large.alt = label.textContent + ', ' + when.textContent;
            snapshot.showModal();
          });
          grid.append(button);
        }
        cursor = data.events.at(-1);
        more.hidden = !data.more;
        status.textContent = grid.childElementCount ? '' : tr('Belum ada deteksi');
      } catch (error) {
        if (id === generation) status.textContent = error.message;
      } finally {
        if (id === generation) more.disabled = false;
      }
    }
    refresh.addEventListener('click', () => load());
    more.addEventListener('click', () => load(true));
    return load;
  }

  const loadHistory = createHistory(historyPanel);
  snapshot.addEventListener('close', () => snapshot.querySelector('img').removeAttribute('src'));
  document.addEventListener('dashboard-panel-changed', () => {
    if (!panel.hidden) {
      notify('');
      loadConfig(true).catch(error => notify(error.message, true));
    }
    if (!historyPanel.hidden) loadHistory();
  });
  setInterval(() => {
    if (config && (!panel.hidden || cameraDialog.open) && !applying && !systemSaving) loadConfig(false).catch(() => {});
  }, 5000);
})();
