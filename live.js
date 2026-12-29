(() => {
  const pageSize = 6;
  const live = document.querySelector('#live-panel');
  const grid = document.querySelector('#live-grid');
  const groupTabs = document.querySelector('#live-groups');
  const groupSelect = document.querySelector('#live-group-select');
  const pageControls = live.querySelector('.page-controls');
  const pageNumber = document.querySelector('#page-number');
  const previous = document.querySelector('#previous-page');
  const next = document.querySelector('#next-page');
  const gridFullscreen = document.querySelector('#live-grid-fullscreen');
  const playerDialog = document.querySelector('#live-player');
  const playerTitle = document.querySelector('#live-player-title');
  const playerMode = document.querySelector('#live-player-mode');
  const video = document.querySelector('#live-player-video');
  const playerStatus = document.querySelector('#live-player-status');
  const playerImage = document.querySelector('#live-player-image');
  const previewFullscreen = document.querySelector('#live-preview-fullscreen');
  const playerRetry = document.querySelector('#live-player-retry');
  const detectionButton = document.querySelector('#camera-card').content.querySelector('.camera-detection');
  const retryDelays = [15, 30, 60, 120, 300];
  const overlayDuration = 3200;
  let playerPreview;
  let playerCamera;
  let pageParked = false;
  let groups = new Map();
  let selectedGroup = null;
  let currentPage = 0;
  let pageCount = 0;
  let tiles = [];
  let renderedCameras = '';

  const visibility = typeof IntersectionObserver === 'function' ? new IntersectionObserver(entries => {
    for (const entry of entries) {
      const tile = tiles.find(item => item.card === entry.target);
      if (!tile) continue;
      tile.visible = entry.isIntersecting;
      syncThumbnail(tile);
    }
  }) : null;

  function gridIsExpanded() {
    return document.fullscreenElement === live || live.classList.contains('live-expanded');
  }

  function updateGridFullscreen() {
    const expanded = gridIsExpanded();
    gridFullscreen.setAttribute('aria-pressed', String(expanded));
    const label = expanded ? tr('Keluar dari layar penuh grid') : tr('Layar penuh grid');
    gridFullscreen.setAttribute('aria-label', label);
    gridFullscreen.querySelector('.live-control-label').textContent = label;
    gridFullscreen.disabled = !expanded && !tiles.length;
  }

  async function exitGridFullscreen() {
    live.classList.remove('live-expanded');
    if (document.fullscreenElement === live) await document.exitFullscreen().catch(() => {});
    updateGridFullscreen();
  }

  gridFullscreen.onclick = async () => {
    if (gridIsExpanded()) {
      await exitGridFullscreen();
      return;
    }
    try {
      await live.requestFullscreen();
    } catch {
      live.classList.add('live-expanded');
    }
    updateGridFullscreen();
  };
  document.addEventListener('fullscreenchange', updateGridFullscreen);
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && live.classList.contains('live-expanded') && !playerDialog.open) exitGridFullscreen();
  });

  function startPlayer(tile) {
    if (playerDialog.open || !tile.enabled) return;
    releasePlayer();
    playerCamera = tile.id;
    playerTitle.textContent = tile.label;
    playerImage.alt = 'Live ' + tile.label;
    playerPreview = {
      id: tile.id, label: tile.label, image: playerImage, message: playerStatus,
      video, protocol: playerMode, retry: playerRetry, focused: true
    };
    playerRetry.onclick = () => resumePlayback(playerPreview);
    playerDialog.showModal();
    tiles.forEach(syncThumbnail);
    startPlayback(playerPreview);
  }

  document.addEventListener('live-preview-request', ({detail: camera}) => {
    startPlayer({id: camera.id, label: camera.label, enabled: camera.live_enabled});
  });

  previewFullscreen.onclick = async () => {
    if (playerDialog.classList.toggle('live-player-expanded')) {
      if (!playerImage.hidden) {
        try {
          await playerImage.requestFullscreen();
          playerDialog.classList.remove('live-player-expanded');
        } catch {}
      }
    }
  };

  function stopPlayback(tile) {
    tile.stopVideo?.();
    tile.stopVideo = null;
    tile.controller?.abort();
    tile.controller = null;
    clearTimeout(tile.timer);
    tile.video.hidden = true;
    tile.protocol.hidden = true;
    if (tile.url) URL.revokeObjectURL(tile.url);
    tile.url = '';
    tile.image.removeAttribute('src');
    tile.image.hidden = true;
    if (tile.focused) previewFullscreen.hidden = true;
  }

  function releasePlayer() {
    if (playerPreview) {
      stopPlayback(playerPreview);
      playerPreview = null;
    }
    playerRetry.hidden = true;
    playerImage.removeAttribute('src');
    playerImage.hidden = true;
    playerDialog.classList.remove('live-player-expanded');
    playerCamera = null;
  }
  playerDialog.addEventListener('close', () => {
    if (playerDialog.open) return;
    releasePlayer();
    tiles.forEach(syncThumbnail);
  });
  window.addEventListener('pagehide', () => {
    pageParked = true;
    releasePlayer();
    if (playerDialog.open) playerDialog.close();
    tiles.forEach(stopPlayback);
  });
  window.addEventListener('pageshow', () => {
    pageParked = false;
    tiles.forEach(syncThumbnail);
  });
  document.addEventListener('visibilitychange', () => {
    tiles.forEach(syncThumbnail);
    if (!playerPreview) return;
    if (document.hidden) stopPlayback(playerPreview);
    else startPlayback(playerPreview);
  });

  function clearTiles() {
    for (const tile of tiles) {
      visibility?.unobserve(tile.card);
      clearTimeout(tile.overlayTimer);
      stopPlayback(tile);
    }
    tiles = [];
    grid.replaceChildren();
  }

  function showPlaceholder(tile, message) {
    if (tile.url) URL.revokeObjectURL(tile.url);
    tile.url = '';
    tile.image.removeAttribute('src');
    tile.image.hidden = true;
    tile.message.hidden = false;
    tile.message.textContent = message;
  }

  function isWatching(tile) {
    if (document.hidden || pageParked) return false;
    return tile.focused ? playerPreview === tile && playerDialog.open :
      !live.hidden && tile.enabled && tile.visible && !playerDialog.open;
  }

  function pausePlayback(tile, retry) {
    stopPlayback(tile);
    const offline = Boolean(retry);
    if (!retry) {
      const failures = tile.failures || 0;
      tile.failures = failures + 1;
      retry = {stopped: failures >= retryDelays.length, retry_in: retryDelays[failures]};
    }
    tile.stopped = retry.stopped;
    tile.retry.hidden = !tile.stopped;
    tile.retryAt = tile.stopped ? 0 : Date.now() + retry.retry_in * 1000;
    if (offline) {
      showPlaceholder(tile, tr(tile.stopped ? 'Kamera offline. Percobaan otomatis dihentikan.' : 'Kamera offline. Mencoba lagi nanti.'));
    } else {
      showPlaceholder(tile, tr(tile.stopped ? 'Siaran tidak tersedia.' : 'Siaran tidak tersedia. Mencoba lagi nanti.'));
    }
    schedulePlayback(tile);
  }

  function schedulePlayback(tile) {
    clearTimeout(tile.timer);
    if (!tile.stopped && isWatching(tile)) {
      tile.timer = setTimeout(() => startPlayback(tile), Math.max(0, tile.retryAt - Date.now()));
    }
  }

  async function resumePlayback(tile) {
    if (!tile || !isWatching(tile)) return;
    tile.retry.disabled = true;
    try {
      const response = await fetch('/api/live/' + encodeURIComponent(tile.id) + '/retry', {
        method: 'POST', headers: {'X-CCTV-Token': token}
      });
      if (response.status === 401) return location.reload();
      if (!isWatching(tile)) return;
      const result = await response.json();
      if (result.live_retry) return pausePlayback(tile, result);
      if (!response.ok) throw new Error(tr(result.error));
      for (const view of new Set([tile, ...tiles.filter(item => item.id === tile.id)])) {
        view.stopped = false;
        view.failures = 0;
        view.retryAt = 0;
        view.retry.hidden = true;
        startPlayback(view);
      }
    } catch (error) {
      showPlaceholder(tile, error.message || tr('Siaran tidak tersedia.'));
    } finally {
      tile.retry.disabled = false;
    }
  }

  function showProtocol(tile, mode, hidden = false) {
    tile.protocol.textContent = mode === 'webrtc' ? (tile.focused ? 'WebRTC' : 'RTC') : mode;
    tile.protocol.title = mode === 'webrtc' ? 'WebRTC' : mode;
    tile.protocol.hidden = hidden;
  }

  async function refreshTile(tile) {
    const {signal} = tile.controller;
    try {
      const response = await fetch('/api/live/' + encodeURIComponent(tile.id), {signal});
      if (signal.aborted) return;
      if (response.status === 401) return location.reload();
      if (response.status === 200) {
        const image = await response.blob();
        if (signal.aborted) return;
        const old = tile.url;
        tile.url = URL.createObjectURL(image);
        tile.image.src = tile.url;
        tile.image.hidden = false;
        tile.message.hidden = true;
        showProtocol(tile, 'JPEG');
        tile.failures = 0;
        tile.lastPicture = Date.now();
        if (old) URL.revokeObjectURL(old);
      } else if (response.status === 409) {
        stopPlayback(tile);
        showPlaceholder(tile, 'Live OFF');
      } else if (response.status === 503) {
        const result = await response.json().catch(() => ({}));
        if (!signal.aborted) pausePlayback(tile, result.live_retry ? result : null);
      } else if (response.status !== 204 || Date.now() - tile.lastPicture >= 18000) {
        pausePlayback(tile);
      }
    } catch {
      if (!signal.aborted) pausePlayback(tile);
    } finally {
      if (!signal.aborted && isWatching(tile)) tile.timer = setTimeout(() => refreshTile(tile), 300);
    }
  }

  function startPlayback(tile) {
    if (!isWatching(tile) || tile.stopVideo || tile.controller || tile.stopped) return;
    if (tile.retryAt > Date.now()) return schedulePlayback(tile);
    tile.retry.hidden = true;
    showPlaceholder(tile, tr('Menunggu video…'));
    tile.video.hidden = false;
    tile.stopVideo = playLiveStream(tile.video, tile.message, {
      id: tile.id, token, progressive: true,
      onMode: mode => showProtocol(tile, mode === 'webrtc' ? mode : 'MSE', !tile.focused),
      onPlaying: () => {
        tile.failures = 0;
        tile.protocol.hidden = false;
      },
      onFailure: error => {
        if (error.liveRetry) {
          pausePlayback(tile, error.liveRetry);
          return true;
        }
        if ([401, 403, 404, 409].includes(error.status)) {
          if (error.status === 401) location.reload();
          return false;
        }
        stopPlayback(tile);
        if (tile.focused) previewFullscreen.hidden = false;
        showPlaceholder(tile, tr('Memuat pratinjau JPEG…'));
        tile.lastPicture = Date.now();
        tile.controller = new AbortController();
        refreshTile(tile);
        return true;
      }
    });
  }

  function syncThumbnail(tile) {
    if (!isWatching(tile)) stopPlayback(tile);
    else startPlayback(tile);
  }

  function setTilePower(tile, enabled) {
    tile.toggle.textContent = enabled ? 'Live OFF' : 'Live ON';
    tile.toggle.setAttribute('aria-label', tile.toggle.textContent + ' · ' + tile.label);
    tile.player.disabled = !enabled;
    if (!enabled && playerCamera === tile.id && playerDialog.open) playerDialog.close();
    if (tile.enabled === enabled) return;
    tile.enabled = enabled;
    if (!enabled) {
      tile.stopped = false;
      tile.failures = 0;
      tile.retryAt = 0;
      tile.retry.hidden = true;
      showPlaceholder(tile, 'Live OFF');
    }
    syncThumbnail(tile);
  }

  function arrangeTiles() {
    grid.dataset.count = tiles.length;
    tiles.forEach((tile, slot) => {
      tile.card.style.setProperty('--live-tile-order', slot);
      tile.card.classList.toggle('live-featured', slot === 0);
      tile.promote.hidden = slot === 0;
    });
  }

  function featureTile(tile) {
    const slot = tiles.indexOf(tile);
    if (slot < 1) return;
    const focusHeld = document.activeElement === tile.promote;
    [tiles[0], tiles[slot]] = [tiles[slot], tiles[0]];
    arrangeTiles();
    if (focusHeld) tile.card.focus({preventScroll: true});
  }

  function revealTileOverlay(tile) {
    clearTimeout(tile.overlayTimer);
    tile.card.classList.add('live-show-overlay');
    tile.overlayTimer = setTimeout(() => tile.card.classList.remove('live-show-overlay'), overlayDuration);
  }

  function makeTile(camera) {
    const card = document.createElement('article');
    card.tabIndex = -1;
    const picture = document.createElement('div');
    picture.className = 'live-picture';
    const preview = document.createElement('video');
    preview.controls = true;
    preview.autoplay = preview.muted = preview.playsInline = true;
    preview.hidden = true;
    const image = document.createElement('img');
    image.hidden = true;
    const label = camera.label;
    preview.setAttribute('aria-label', 'Live ' + label);
    image.alt = 'Live ' + label;
    const message = document.createElement('span');
    message.textContent = tr('Menunggu video…');
    const promote = document.createElement('button');
    promote.type = 'button';
    promote.className = 'live-promote';
    promote.title = tr('Jadikan kamera utama');
    promote.setAttribute('aria-label', promote.title + ' · ' + label);
    picture.append(preview, image, message, promote);
    const caption = document.createElement('div');
    caption.className = 'live-caption';
    const title = document.createElement('h3');
    title.id = 'live-name-' + camera.id;
    title.textContent = label;
    card.setAttribute('aria-labelledby', title.id);
    caption.append(title);
    const actions = document.createElement('div');
    actions.className = 'live-caption-actions';
    let detection = null;
    if (activeAccount?.superadmin) {
      const share = document.createElement('button');
      share.type = 'button';
      share.className = 'live-share';
      share.textContent = '↗';
      share.title = tr('Bagikan alamat stream');
      share.setAttribute('aria-label', share.title + ' · ' + label);
      share.setAttribute('aria-haspopup', 'dialog');
      share.setAttribute('aria-controls', 'camera-share-dialog');
      share.onclick = () => shareCamera(camera);
      actions.append(share);
      detection = detectionButton.cloneNode(true);
      renderDetectionIcon(detection, camera);
      detection.onclick = () => document.dispatchEvent(new CustomEvent('ai-camera-request', {
        detail: {id: camera.id, label}
      }));
      actions.append(detection);
    }
    const toggle = document.createElement('button');
    toggle.type = 'button';
    toggle.hidden = !activeAccount?.superadmin;
    const player = document.createElement('button');
    player.type = 'button';
    player.title = tr('Buka pemutar Live');
    player.className = 'live-open-player';
    player.setAttribute('aria-label', tr('Buka pemutar Live') + ' · ' + label);
    player.setAttribute('aria-haspopup', 'dialog');
    player.setAttribute('aria-controls', 'live-player');
    const protocol = document.createElement('span');
    protocol.className = 'live-protocol';
    protocol.hidden = true;
    const retry = document.createElement('button');
    retry.type = 'button';
    retry.className = 'live-retry';
    retry.textContent = '↻';
    retry.title = tr('Coba lagi');
    retry.setAttribute('aria-label', retry.title);
    retry.hidden = true;
    actions.append(retry, protocol, player, toggle);
    if (activeAccount?.superadmin && camera.managed) {
      const edit = document.createElement('button');
      edit.type = 'button';
      edit.className = 'live-edit';
      edit.textContent = '✎';
      edit.title = tr('Edit kamera');
      edit.setAttribute('aria-label', edit.title + ' · ' + label);
      edit.setAttribute('aria-haspopup', 'dialog');
      edit.setAttribute('aria-controls', 'camera-editor');
      edit.onclick = () => openCameraEditor(camera.id);
      actions.insertBefore(edit, toggle);
    }
    caption.append(actions);
    card.append(picture, caption);
    const tile = {id: camera.id, label, card, video: preview, image, message, protocol, toggle, player, retry, promote, detection, visible: !visibility};
    let revealOnTouch = false;
    card.addEventListener('pointerdown', event => {
      revealOnTouch = event.pointerType === 'touch' && event.target === promote &&
        !card.classList.contains('live-show-overlay');
      if (event.pointerType === 'touch') revealTileOverlay(tile);
    });
    promote.onclick = event => {
      if (event.detail && revealOnTouch) return;
      featureTile(tile);
    };
    retry.onclick = () => resumePlayback(tile);
    player.onclick = () => startPlayer(tile);
    toggle.onclick = async () => {
      toggle.disabled = true;
      try {
        await control(tile.id, tile.enabled ? 'live-off' : 'live-on');
      } finally {
        toggle.disabled = false;
      }
    };
    tiles.push(tile);
    grid.append(card);
    revealTileOverlay(tile);
    visibility?.observe(card);
    setTilePower(tile, camera.live_enabled);
  }

  function renderPage() {
    clearTiles();
    const ids = groups.get(selectedGroup)?.ids || [];
    pageCount = Math.ceil(ids.length / pageSize);
    currentPage = Math.min(currentPage, Math.max(0, pageCount - 1));
    const start = currentPage * pageSize;
    pageControls.hidden = pageCount <= 1;
    pageNumber.textContent = pageCount ? (currentPage + 1) + ' / ' + pageCount : '';
    previous.disabled = currentPage === 0;
    next.disabled = currentPage >= pageCount - 1;
    document.querySelector('#live-empty').hidden = ids.length > 0;
    if (selectedGroup !== null) groupSelect.value = selectedGroup;
    for (const button of groupTabs.querySelectorAll('button')) {
      button.setAttribute('aria-pressed', String(button.dataset.group === selectedGroup));
    }
    const byId = new Map(cameraList.map(camera => [camera.id, camera]));
    for (const id of ids.slice(start, start + pageSize)) makeTile(byId.get(id));
    arrangeTiles();
    grid.scrollTop = 0;
    updateGridFullscreen();
  }

  function layoutKey(cameras) {
    return JSON.stringify(cameras.map(({id, label, group, group_label, live_order, managed}) =>
      [id, label, group, group_label, live_order, managed]));
  }

  function selectGroup(id) {
    if (id === selectedGroup) return;
    selectedGroup = id;
    currentPage = 0;
    renderPage();
  }

  groupSelect.onchange = () => selectGroup(groupSelect.value);

  function renderGroups() {
    if (!cameraList) return;
    renderedCameras = layoutKey(cameraList);
    groups = new Map();
    for (const camera of cameraList) {
      if (!groups.has(camera.group)) {
        const label = camera.group ? camera.group_label || camera.group : tr('Tanpa grup');
        groups.set(camera.group, {label, ids: []});
      }
      groups.get(camera.group).ids.push(camera.id);
    }
    const tabs = [...groups].sort(([a, first], [b, second]) =>
      Number(!a) - Number(!b) || cameraNames.compare(first.label, second.label));
    if (!groups.has(selectedGroup)) {
      selectedGroup = tabs[0]?.[0] ?? null;
      currentPage = 0;
    }
    groupSelect.disabled = !tabs.length;
    groupSelect.replaceChildren(...tabs.map(([id, group]) => new Option(group.label, id)));
    groupTabs.replaceChildren(...tabs.map(([id, group]) => {
      const button = document.createElement('button');
      button.type = 'button';
      button.dataset.group = id;
      button.textContent = group.label;
      button.title = group.label;
      button.onclick = () => selectGroup(id);
      return button;
    }));
    renderPage();
  }

  document.addEventListener('dashboard-panel-changed', () => {
    if (playerDialog.open) playerDialog.close();
    if (live.hidden) {
      exitGridFullscreen();
      clearTiles();
    } else {
      renderGroups();
    }
  });
  previous.onclick = () => {
    if (currentPage === 0) return;
    currentPage--;
    renderPage();
  };
  next.onclick = () => {
    if (currentPage >= pageCount - 1) return;
    currentPage++;
    renderPage();
  };
  document.addEventListener('cameras-loaded', () => {
    if (playerDialog.open && !cameraList.some(camera => camera.id === playerCamera && camera.live_enabled)) {
      playerDialog.close();
    }
    if (live.hidden) return;
    if (layoutKey(cameraList) !== renderedCameras) {
      renderGroups();
    } else {
      const cameras = new Map(cameraList.map(camera => [camera.id, camera]));
      for (const tile of tiles) {
        const camera = cameras.get(tile.id);
        setTilePower(tile, camera.live_enabled);
        if (tile.detection) renderDetectionIcon(tile.detection, camera);
      }
    }
  });
  document.addEventListener('ai-camera-saved', ({detail}) => {
    const tile = tiles.find(tile => tile.id === detail.id);
    if (tile?.detection) renderDetectionIcon(tile.detection, {label: tile.label, detection_enabled: detail.enabled});
  });
})();
