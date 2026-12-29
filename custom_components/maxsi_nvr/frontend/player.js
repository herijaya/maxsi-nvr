// The shared MAXsi NVR player core, packaged as a Home Assistant module.
const tr = message => message;

export const playLiveStream = (() => {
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

  function sourceBuffer(media, init) {
    const codec = codecFromInit(init);
    if (!codec) throw new Error(tr('Metadata codec video tidak lengkap.'));
    const audio = new TextDecoder('latin1').decode(init).includes('mp4a') ? ',mp4a.40.2' : '';
    const mime = 'video/mp4; codecs="' + codec + audio + '"';
    if (!MediaSource.isTypeSupported(mime)) {
      throw Object.assign(new Error(tr('Browser tidak mendukung codec untuk MSE.') + ' (' + codec + audio + ')'), {
        unsupportedMSE: true,
        hevc: /^(hvc1|hev1)\./.test(codec)
      });
    }
    return media.addSourceBuffer(mime);
  }

  async function progressiveMediaSource(video, checked, signal) {
    if (!window.MediaSource) throw new Error(tr('MSE tidak tersedia di browser ini.'));
    const media = new MediaSource();
    const objectURL = URL.createObjectURL(media);
    video.src = objectURL;
    let reader;
    try {
      await waitForEvent(media, 'sourceopen', signal);
      reader = (await checked('live.mp4')).body.getReader();
      let init = new Uint8Array();
      let buffer;
      let started = false;
      while (!signal.aborted) {
        const {value, done} = await reader.read();
        if (done) throw new Error(tr('Siaran terputus.'));
        let data = value;
        if (!buffer) {
          const joined = new Uint8Array(init.length + value.length);
          joined.set(init);
          joined.set(value, init.length);
          init = joined;
          const boxes = new DataView(init.buffer);
          for (let offset = 0; offset + 8 <= init.length;) {
            const size = boxes.getUint32(offset);
            if (size < 8 || size > 1_048_576) throw new Error(tr('Metadata codec video tidak lengkap.'));
            if (offset + size > init.length) break;
            offset += size;
            if (boxes.getUint32(offset - size + 4) !== 0x6d6f6f76) continue; // moov
            buffer = sourceBuffer(media, init.buffer.slice(0, offset));
            data = init;
            init = null;
            break;
          }
          if (!buffer) continue;
        }
        await update(buffer, () => buffer.appendBuffer(data), signal);
        if (!buffer.buffered.length) continue;
        const start = buffer.buffered.start(0);
        const end = buffer.buffered.end(buffer.buffered.length - 1);
        if (!started) {
          video.currentTime = start;
          video.play().catch(() => {});
          started = true;
        }
        if (end - video.currentTime > 6) video.currentTime = Math.max(start, end - 1);
        if (end - start > 40) await update(buffer, () => buffer.remove(start, end - 25), signal);
      }
      signal.throwIfAborted();
    } finally {
      reader?.cancel().catch(() => {});
      URL.revokeObjectURL(objectURL);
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
            buffer = sourceBuffer(media, init);
            await update(buffer, () => buffer.appendBuffer(init), signal);
            // The playlist contains independent segments. Join at its live edge.
            sequence = first + Math.max(0, segments.length - 1) - 1;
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
            if (!started) video.play().catch(() => {});
          }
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

  return function play(video, status, {id, query = '', mode = 'auto', token = '', audio = true, progressive = false, mseFirst = false, mseTimeout = mode === 'auto' ? 15000 : 0, fetchStream, onMode, onPlaying, onFailure}) {
    const root = new AbortController();
    const show = message => { status.textContent = message; };
    const host = location.hostname;
    const local = host === 'localhost' || host === '[::1]' || host.endsWith('.local') ||
      /^(?:127\.|10\.|192\.168\.|172\.(?:1[6-9]|2\d|3[01])\.)\d+(?:\.\d+)+$/.test(host);
    const canFallback = error => !root.signal.aborted && !error.liveRetry && ![401, 403, 404, 409].includes(error.status);
    async function attempt(selected, preferAudio = false) {
      const attempt = new AbortController();
      const signal = AbortSignal.any([root.signal, attempt.signal]);
      onMode?.(selected);
      const startupTimeout = selected === 'mse' ? mseTimeout : mode === 'auto' ? 6500 : 0;
      const startupTimer = startupTimeout ?
        setTimeout(() => attempt.abort(new Error(tr('Siaran terputus.'))), startupTimeout) : null;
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
          if (progressive) {
            try {
              await progressiveMediaSource(video, checked, signal);
              return;
            } catch (error) {
              if (signal.aborted || error.liveRetry || error.unsupportedMSE || [401, 403, 409].includes(error.status)) throw error;
              reset();
            }
          }
          await mediaSource(video, checked, signal);
        }
        signal.throwIfAborted();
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
      const first = local && !mseFirst ? 'webrtc' : 'mse';
      try {
        await attempt(first, first === 'webrtc' && audio);
      } catch (error) {
        // This relay offers H.264 over WebRTC. For an unsupported HEVC Live
        // stream, let the dashboard fall back directly to its JPEG preview.
        if (!canFallback(error) || (progressive && error.hevc)) throw error;
        reset();
        if (first === 'mse') {
          show(tr('MSE tidak tersedia. Mencoba WebRTC…'));
          return attempt('webrtc');
        }
        show(tr(error.audioFallback ? 'Memuat audio melalui MSE…' : 'WebRTC tidak tersedia. Mencoba MSE…'));
        try {
          await attempt('mse');
        } catch (fallbackError) {
          if (!error.audioFallback || !canFallback(fallbackError) || (progressive && fallbackError.hevc)) throw fallbackError;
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
