(() => {
  const panel = document.querySelector('#playback-panel');
  const diskPicker = document.querySelector('#playback-disk');
  const cameraPicker = document.querySelector('#playback-camera');
  const datePicker = document.querySelector('#playback-date');
  const clearDate = document.querySelector('#playback-clear-date');
  const path = document.querySelector('#playback-path');
  const status = document.querySelector('#playback-status');
  const items = document.querySelector('#playback-items');
  const pages = document.querySelector('#playback-pages');
  const pageLabel = document.querySelector('#playback-page');
  const prev = document.querySelector('#playback-prev');
  const next = document.querySelector('#playback-next');
  const dialog = document.querySelector('#playback-dialog');
  const title = document.querySelector('#playback-title');
  const video = document.querySelector('#playback-video');
  const videoPrev = document.querySelector('#playback-video-prev');
  const videoNext = document.querySelector('#playback-video-next');
  const videoStatus = document.querySelector('#playback-video-status');
  const download = document.querySelector('#playback-download');
  const date = new Intl.DateTimeFormat(uiLanguage, {dateStyle: 'short', timeStyle: 'short'});
  const number = new Intl.NumberFormat(uiLanguage, {maximumFractionDigits: 1});
  let disk = '';
  let folder = '';
  let page = 1;
  let request;
  let cameras = [];
  let playback;

  async function fetchPlayback(url, signal) {
    const response = await fetch(url, {signal});
    if (response.status === 401) location.reload();
    const data = await response.json();
    if (!response.ok) throw new Error(tr(data.error));
    return data;
  }

  function fetchFolder(location, index, signal) {
    const params = new URLSearchParams({disk: location.disk, folder: location.folder, page: index});
    if (location.day) params.set('date', location.day);
    return fetchPlayback('/api/playback/folder?' + params, signal);
  }

  function startRequest() {
    request?.abort();
    request = new AbortController();
    items.replaceChildren();
    pages.hidden = true;
    status.textContent = tr('Memuat rekaman…');
    return request.signal;
  }

  function renderPath() {
    const parts = folder ? folder.split('/') : [];
    const steps = [disk, ...parts];
    path.replaceChildren(...steps.map((text, index) => {
      const step = document.createElement(index === steps.length - 1 ? 'span' : 'button');
      step.textContent = text;
      if (step instanceof HTMLButtonElement) {
        step.type = 'button';
        step.onclick = () => openFolder(parts.slice(0, index).join('/'), 1);
      } else {
        step.setAttribute('aria-current', 'location');
      }
      return step;
    }));
  }

  function row(name, kind, open, detail = '') {
    const item = document.createElement('li');
    const button = document.createElement('button');
    const text = document.createElement('span');
    const icon = document.createElement('span');
    icon.className = 'playback-item-icon ' + kind;
    icon.setAttribute('aria-hidden', 'true');
    text.textContent = name;
    button.type = 'button';
    button.append(icon, text);
    if (detail) {
      const meta = document.createElement('small');
      meta.textContent = detail;
      button.append(meta);
    }
    button.onclick = open;
    item.append(button);
    return item;
  }

  async function openFolder(name, index) {
    if (!disk) return;
    const signal = startRequest();
    folder = name;
    const active = cameras.find(camera => camera.id === cameraPicker.value && camera.disk === disk && camera.folder === folder) ||
      cameras.find(camera => camera.disk === disk && camera.folder === folder);
    cameraPicker.value = active?.id || '';
    clearDate.hidden = !datePicker.value;
    renderPath();
    try {
      const location = {disk, folder, day: datePicker.value};
      const data = await fetchFolder(location, index, signal);
      if (signal.aborted) return;
      const folders = data.folders.map(child => row(child, 'folder', () => {
        openFolder(folder ? folder + '/' + child : child, 1);
      }));
      const files = data.files.map((file, index) => {
        const size = file.size >= 2 ** 30 ? number.format(file.size / 2 ** 30) + ' GiB' :
          number.format(file.size / 2 ** 20) + ' MiB';
        return row(file.name, 'recording', () => {
          playback = {...location, data, index, controller: new AbortController()};
          dialog.showModal();
          play();
        }, date.format(new Date(file.modified_at)) + ' · ' + size);
      });
      items.replaceChildren(...folders, ...files);
      status.textContent = folders.length || files.length ? '' :
        (datePicker.value ? tr('Tidak ada rekaman pada tanggal ini.') : tr('Folder ini belum berisi rekaman.'));
      page = data.page;
      pages.hidden = data.pages <= 1;
      pageLabel.textContent = page + ' / ' + data.pages;
      prev.disabled = page <= 1;
      next.disabled = page >= data.pages;
    } catch (error) {
      if (!signal.aborted) status.textContent = error.message || tr('Folder tidak dapat dimuat.');
    }
  }

  async function loadDisks() {
    const signal = startRequest();
    diskPicker.disabled = true;
    cameraPicker.disabled = true;
    try {
      const [available, targets] = await Promise.all([
        fetchPlayback('/api/playback/disks', signal),
        fetchPlayback('/api/playback/cameras', signal)
      ]);
      if (signal.aborted) return;
      diskPicker.replaceChildren(...available.map(info => {
        const option = new Option(info.mounted ? info.name : info.name + tr(' (tidak terpasang)'), info.name);
        option.disabled = !info.mounted;
        return option;
      }));
      const selected = available.find(info => info.name === disk && info.mounted) || available.find(info => info.mounted);
      if (!selected) {
        disk = '';
        folder = '';
        path.replaceChildren();
        status.textContent = tr('Tidak ada disk rekaman yang tersedia.');
        return;
      }
      if (disk !== selected.name) {
        folder = '';
        page = 1;
      }
      disk = diskPicker.value = selected.name;
      diskPicker.disabled = false;
      const mounted = new Set(available.filter(info => info.mounted).map(info => info.name));
      cameras = targets.filter(camera => mounted.has(camera.disk))
        .sort((a, b) => a.label.localeCompare(b.label, 'id', {numeric: true}));
      cameraPicker.replaceChildren(new Option(tr('Pilih kamera'), ''), ...cameras.map(camera => new Option(camera.label, camera.id)));
      cameraPicker.disabled = cameras.length === 0;
      openFolder(folder, page);
    } catch (error) {
      if (!signal.aborted) status.textContent = error.message || tr('Disk tidak dapat dimuat.');
    }
  }

  function updateVideoSteps() {
    const {data, index, busy} = playback;
    // The file list is newest first, so Next plays toward the present.
    videoPrev.disabled = busy || (index === data.files.length - 1 && data.page >= data.pages);
    videoNext.disabled = busy || (index === 0 && data.page <= 1);
  }

  function play() {
    const {disk, folder, data, index} = playback;
    const file = data.files[index].name;
    const params = new URLSearchParams({disk, folder, file});
    const url = '/api/playback/file?' + params;
    title.textContent = file;
    videoStatus.hidden = true;
    download.href = url + '&download=1';
    download.download = file;
    video.src = url;
    updateVideoSteps();
    video.play().catch(() => {});
  }

  async function stepVideo(offset) {
    const current = playback;
    if (!dialog.open || !current || current.busy || (offset < 0 ? videoNext.disabled : videoPrev.disabled)) return;
    const index = current.index + offset;
    const {data} = current;
    if (index >= 0 && index < data.files.length) {
      current.index = index;
      play();
      return;
    }

    current.busy = true;
    updateVideoSteps();
    const {signal} = current.controller;
    try {
      const seen = new Set(data.files.map(file => file.name));
      for (let page = data.page + offset; page >= 1 && page <= data.pages; page += offset) {
        const adjacent = await fetchFolder(current, page, signal);
        if (signal.aborted || !dialog.open) return;
        if (adjacent.page !== page) break;
        const unseen = file => !seen.has(file.name);
        const target = offset > 0 ? adjacent.files.findIndex(unseen) : adjacent.files.findLastIndex(unseen);
        if (target === -1) continue;
        current.data = adjacent;
        current.index = target;
        play();
        return;
      }
    } catch (error) {
      if (signal.aborted) return;
      videoStatus.textContent = error.message || tr('Folder tidak dapat dimuat.');
      videoStatus.hidden = false;
    } finally {
      if (playback === current) {
        current.busy = false;
        updateVideoSteps();
      }
    }
  }

  videoPrev.onclick = () => stepVideo(1);
  videoNext.onclick = () => stepVideo(-1);
  video.addEventListener('ended', () => stepVideo(-1));
  video.addEventListener('error', () => {
    if (!dialog.open) return;
    videoStatus.textContent = tr('Browser tidak bisa memutar file ini. Gunakan Download untuk membukanya di pemutar lain.');
    videoStatus.hidden = false;
  });
  dialog.addEventListener('close', () => {
    playback?.controller.abort();
    playback = undefined;
    video.pause();
    video.removeAttribute('src');
    video.load();
    download.removeAttribute('href');
  });
  dialog.addEventListener('click', event => {
    if (event.target !== dialog) return;
    const bounds = dialog.getBoundingClientRect();
    if (event.clientX < bounds.left || event.clientX > bounds.right ||
        event.clientY < bounds.top || event.clientY > bounds.bottom) dialog.close();
  });
  diskPicker.onchange = () => {
    disk = diskPicker.value;
    openFolder('', 1);
  };
  cameraPicker.onchange = () => {
    const selected = cameras.find(camera => camera.id === cameraPicker.value);
    if (selected) {
      disk = diskPicker.value = selected.disk;
      openFolder(selected.folder, 1);
    } else {
      openFolder('', 1);
    }
  };
  datePicker.onchange = () => openFolder(folder, 1);
  clearDate.onclick = () => {
    datePicker.value = '';
    openFolder(folder, 1);
  };
  prev.onclick = () => openFolder(folder, page - 1);
  next.onclick = () => openFolder(folder, page + 1);
  document.addEventListener('dashboard-panel-changed', () => {
    if (panel.hidden) {
      request?.abort();
      if (dialog.open) dialog.close();
    } else {
      loadDisks();
    }
  });
})();
