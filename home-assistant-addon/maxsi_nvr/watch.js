const playLiveStream = (() => {
  function codecFromInit(init) {
    const bytes = new Uint8Array(init);
    const view = new DataView(init);
    const tag = (i, value) => [...value].every((char, index) => bytes[i + index] === char.charCodeAt(0));
    const hex = value => value.toString(16).padStart(2, '0');
    let hevc = 'hvc1';
    for (let i = 4; i < bytes.length - 17; i++) {
      if (tag(i, 'hev1')) hevc = 'hev1';
      if (tag(i, 'avcC') && bytes[i + 4] === 1) {
        return 'avc1.' + Array.from(bytes.slice(i + 5, i + 8), hex).join('');
      }
      if (tag(i, 'hvcC') && i + 27 <= bytes.length && view.getUint32(i - 4) >= 31 &&
          bytes[i + 4] === 1 && bytes[i + 26] > 0) {
        const profile = bytes[i + 5];
        const compat = view.getUint32(i + 6).toString(2).padStart(32, '0');
        const flags = parseInt([...compat].reverse().join(''), 2).toString(16);
        const constraints = Array.from(bytes.slice(i + 10, i + 16), hex);
        while (constraints.at(-1) === '00') constraints.pop();
        return [hevc, ['','A','B','C'][profile >> 6] + (profile & 31), flags,
          (profile & 32 ? 'H' : 'L') + bytes[i + 16], ...constraints].join('.');
      }
    }
    return '';
  }


  function waitForEvent(target, type, signal) {
    return new Promise((resolve, reject) => {
      function finish(callback) {
        target.removeEventListener(type, ready);
        signal.removeEventListener('abort', aborted);
        callback();
      }
      const ready = () => finish(resolve);
      const aborted = () => finish(() => reject(signal.reason));
      if (signal.aborted) return aborted();
      target.addEventListener(type, ready, {once: true});
      signal.addEventListener('abort', aborted, {once: true});
    });
  }

  function update(buffer, action, signal) {
    return new Promise((resolve, reject) => {
      function finish(callback) {
        buffer.removeEventListener('updateend', ready);
        buffer.removeEventListener('error', failed);
        signal.removeEventListener('abort', aborted);
        callback();
      }
      const ready = () => finish(resolve);
      const failed = () => finish(() => reject(new Error(tr('Browser tidak bisa membaca segmen video.'))));
      const aborted = () => finish(() => reject(signal.reason));
      if (signal.aborted) return aborted();
      buffer.addEventListener('updateend', ready);
      buffer.addEventListener('error', failed);
      signal.addEventListener('abort', aborted, {once: true});
      try {
        action();
      } catch (error) {
        finish(() => reject(error));
      }
    });
  }

  async function webRTC(video, checked, signal, audio, preferAudio) {
    if (!window.RTCPeerConnection) throw new Error(tr('WebRTC tidak tersedia di browser ini.'));
    const peer = new RTCPeerConnection();
    const stream = new MediaStream();
    let timer;
    try {
      await new Promise((resolve, reject) => {
        const failed = () => reject(new Error(tr('Siaran terputus.')));
        const options = {signal};
        timer = setTimeout(failed, 18000);
        video.addEventListener('playing', () => clearTimeout(timer), options);
        video.addEventListener('error', failed, options);
        signal.addEventListener('abort', resolve, {once: true});
        peer.addTransceiver('video', {direction: 'recvonly'});
        if (audio) peer.addTransceiver('audio', {direction: 'recvonly'});
        peer.ontrack = event => {
          if (signal.aborted) return;
          stream.addTrack(event.track);
          if (event.track.kind === 'video') {
            video.srcObject = stream;
            video.play().catch(() => {});
          }
          event.track.addEventListener('ended', failed, options);
        };
        peer.onconnectionstatechange = () => {
          if (['failed', 'disconnected', 'closed'].includes(peer.connectionState)) failed();
        };
        (async () => {
          await peer.setLocalDescription(await peer.createOffer());
          const gatherUntil = AbortSignal.any([signal, AbortSignal.timeout(4000)]);
          while (peer.iceGatheringState !== 'complete' && !gatherUntil.aborted) {
            await waitForEvent(peer, 'icegatheringstatechange', gatherUntil).catch(() => {});
          }
          signal.throwIfAborted();
          const response = await checked('whep', {
            method: 'POST', headers: {'Content-Type': 'application/sdp'}, body: peer.localDescription.sdp
          });
          if (preferAudio && response.headers.get('X-Maxsi-Audio') === 'mse' &&
              window.MediaSource?.isTypeSupported('audio/mp4; codecs="mp4a.40.2"')) {
            throw Object.assign(new Error(tr('Audio tersedia melalui MSE.')), {audioFallback: true});
          }
          await peer.setRemoteDescription({type: 'answer', sdp: await response.text()});
        })().catch(reject);
      });
    } finally {
      clearTimeout(timer);
      peer.onconnectionstatechange = null;
      peer.close();
    }
  }

  async function mediaSource(video, checked, signal) {
    if (!window.MediaSource) throw new Error(tr('MSE tidak tersedia di browser ini.'));
    const media = new MediaSource();
    const objectURL = URL.createObjectURL(media);
    video.src = objectURL;
    try {
      await waitForEvent(media, 'sourceopen', AbortSignal.any([signal, AbortSignal.timeout(8000)]));
      let started = false;
      video.addEventListener('playing', () => { started = true; }, {once: true, signal});
      let buffer;
      let sequence = -1;
      let failures = 0;
      while (!signal.aborted) {
        try {
          const playlist = await checked('index.m3u8');
          const lines = (await playlist.text()).trim().split(/\r?\n/);
          const first = Number(lines.find(line => line.startsWith('#EXT-X-MEDIA-SEQUENCE:'))?.split(':')[1] || 0);
          const segments = lines.filter(line => line && !line.startsWith('#'));
          if (!buffer) {
            const initPath = lines.find(line => line.startsWith('#EXT-X-MAP:'))?.match(/URI="([^"]+)"/)?.[1];
            if (!initPath) throw new Error(tr('Segmen awal MSE tidak tersedia.'));
            const init = await (await checked(initPath)).arrayBuffer();
            const codec = codecFromInit(init);
            const tags = new TextDecoder('latin1').decode(init);
            const audioCodec = tags.includes('mp4a') ? ',mp4a.40.2' : '';
            const mime = 'video/mp4; codecs="' + codec + audioCodec + '"';
            if (!codec) throw new Error(tr('Metadata codec video tidak lengkap.'));
            if (!MediaSource.isTypeSupported(mime)) throw new Error(tr('Browser tidak mendukung codec untuk MSE.') + ' (' + codec + audioCodec + ')');
            buffer = media.addSourceBuffer(mime);
            await update(buffer, () => buffer.appendBuffer(init), signal);
          }
          for (const [index, segment] of segments.entries()) {
            if (first + index <= sequence) continue;
            const data = await (await checked(segment)).arrayBuffer();
            await update(buffer, () => buffer.appendBuffer(data), signal);
            sequence = first + index;
            if (buffer.buffered.length && (video.currentTime < buffer.buffered.start(0) ||
                video.currentTime > buffer.buffered.end(buffer.buffered.length - 1))) {
              video.currentTime = buffer.buffered.start(buffer.buffered.length - 1);
            }
          }
          // Retry autoplay until playback starts, then let the browser's Pause control work.
          if (video.readyState > 0 && !started) video.play().catch(() => {});
          if (buffer.buffered.length) {
            const start = buffer.buffered.start(0);
            const end = buffer.buffered.end(buffer.buffered.length - 1);
            if (end - start > 40) await update(buffer, () => buffer.remove(start, end - 25), signal);
          }
          failures = 0;
        } catch (error) {
          if (error.liveRetry || ![404, 503].includes(error.status) || ++failures >= 5) throw error;
        }
        await new Promise(resolve => setTimeout(resolve, 900));
      }
    } finally {
      URL.revokeObjectURL(objectURL);
    }
  }

  return function play(video, status, {id, query = '', mode = 'auto', token = '', audio = true, mseTimeout, fetchStream, onMode, onPlaying, onFailure}) {
    const root = new AbortController();
    const show = message => { status.textContent = message; };
    async function attempt(selected, preferAudio = false) {
      const attempt = new AbortController();
      const signal = AbortSignal.any([root.signal, attempt.signal]);
      onMode?.(selected);
      const startupTimer = selected === 'mse' && mseTimeout ?
        setTimeout(() => attempt.abort(new Error(tr('Siaran terputus.'))), mseTimeout) : null;
      video.addEventListener('playing', () => {
        clearTimeout(startupTimer);
        show('');
        onPlaying?.();
      }, {signal});
      async function checked(path, options = {}) {
        const headers = new Headers(options.headers);
        if (token && options.method === 'POST') headers.set('X-CCTV-Token', token);
        const request = {...options, headers, signal};
        const response = fetchStream ? await fetchStream(path, request) :
          await fetch('/stream/' + encodeURIComponent(id) + '/' + path +
            (path.includes('?') ? '' : query), request);
        if (!response.ok) {
          const payload = await response.json().catch(() => ({}));
          const error = new Error(tr(payload.error) || tr('Siaran tidak dapat dibuka.'));
          error.status = response.status;
          if (payload.live_retry) error.liveRetry = payload;
          throw error;
        }
        return response;
      }
      try {
        if (selected === 'webrtc') {
          await webRTC(video, checked, signal, audio, preferAudio);
        } else {
          video.addEventListener('error', () => attempt.abort(new Error(tr('Browser tidak mendukung codec stream ini.'))), {signal});
          await mediaSource(video, checked, signal);
          signal.throwIfAborted();
        }
      } finally {
        clearTimeout(startupTimer);
        attempt.abort();
      }
    }
    function reset() {
      video.pause();
      video.srcObject = null;
      video.removeAttribute('src');
      video.load();
    }
    show(tr('Menghubungkan…'));
    (async () => {
      if (mode !== 'auto') return attempt(mode);
      try {
        await attempt('webrtc', audio);
      } catch (error) {
        if (root.signal.aborted || error.liveRetry || [401, 403, 404, 409].includes(error.status)) throw error;
        reset();
        show(tr(error.audioFallback ? 'Memuat audio melalui MSE…' : 'WebRTC tidak tersedia. Mencoba MSE…'));
        try {
          await attempt('mse');
        } catch (fallbackError) {
          if (!error.audioFallback || root.signal.aborted || fallbackError.liveRetry ||
              [401, 403, 404, 409].includes(fallbackError.status)) throw fallbackError;
          reset();
          await attempt('webrtc');
        }
      }
    })().catch(error => {
      if (!root.signal.aborted && !onFailure?.(error)) show(error.message || tr('Siaran tidak tersedia.'));
    });
    return () => {
      root.abort();
      reset();
    };
  };
})();

(() => {
  const video = document.querySelector('#shared-video');
  if (!video) return;
  const status = document.querySelector('#shared-status');
  const [, , id, mode] = location.pathname.split('/');
  if (mode === 'auto') {
    playEmbeddedCamera(id, video, status);
    return;
  }
  if (new URLSearchParams(location.search).get('source') === 'record') {
    document.title = tr('Rekam · MAXsi NVR');
    document.querySelector('h1').textContent = tr('Rekam');
  }
  window.addEventListener('pagehide', playLiveStream(video, status, {id, mode, query: location.search}), {once: true});
})();

function playEmbeddedCamera(id, video, status) {
  document.body.classList.add('embedded-watch');
  document.querySelector('.shared-watch h1').hidden = true;
  const image = document.querySelector('#shared-image');
  const badge = document.querySelector('#shared-mode');
  const params = new URLSearchParams(location.search);
  params.set('embed', '1');
  const query = '?' + params.toString();
  const runtime = new AbortController();
  const {signal} = runtime;
  let stopVideo;
  let timer;
  let selectedMode;
  let imageURL;

  function displayMode(name) {
    badge.textContent = name;
    badge.hidden = false;
    status.textContent = '';
  }

  function waitForRetry(state) {
    status.textContent = tr(state.error);
    if (state.retry_in > 0) {
      timer = setTimeout(start, state.retry_in * 1000);
    }
  }

  async function showJPEG() {
    video.hidden = true;
    status.textContent = tr('Memuat pratinjau JPEG…');
    let lastFrame = Date.now();
    const endpoint = '/stream/' + encodeURIComponent(id) + '/frame.jpg' + query;
    try {
      while (!signal.aborted) {
        const response = await fetch(endpoint, {signal});
        if (response.status === 200) {
          const next = await response.blob();
          if (signal.aborted) return;
          if (imageURL) URL.revokeObjectURL(imageURL);
          imageURL = URL.createObjectURL(next);
          image.src = imageURL;
          image.hidden = false;
          displayMode('JPEG');
          lastFrame = Date.now();
        } else if (response.status !== 204 || Date.now() - lastFrame > 18000) {
          const state = await response.json().catch(() => ({}));
          if (signal.aborted) return;
          if (state.live_retry) waitForRetry(state);
          else status.textContent = tr(state.error || 'Siaran tidak tersedia.');
          return;
        }
        await new Promise(resolve => setTimeout(resolve, 300));
      }
    } catch {
      if (!signal.aborted) status.textContent = tr('Siaran tidak tersedia.');
    }
  }

  function start() {
    if (signal.aborted) return;
    if (imageURL) URL.revokeObjectURL(imageURL);
    imageURL = '';
    image.hidden = true;
    video.hidden = false;
    badge.hidden = true;
    stopVideo = playLiveStream(video, status, {
      id, query, mseTimeout: 18000,
      onMode: mode => { selectedMode = mode; },
      onPlaying: () => displayMode(selectedMode === 'webrtc' ? 'RTC' : 'MSE'),
      onFailure: error => {
        stopVideo?.();
        stopVideo = null;
        badge.hidden = true;
        if (error.liveRetry) {
          waitForRetry(error.liveRetry);
        } else if ([401, 403, 404, 409].includes(error.status)) {
          status.textContent = error.message;
        } else {
          showJPEG();
        }
        return true;
      }
    });
  }

  window.addEventListener('pagehide', () => {
    runtime.abort();
    clearTimeout(timer);
    stopVideo?.();
    if (imageURL) URL.revokeObjectURL(imageURL);
  }, {once: true});
  start();
}
