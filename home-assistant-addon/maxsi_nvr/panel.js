const tr = key => key;

(() => {
  const picker = document.querySelector('#camera');
  if (!picker) return;
  const video = document.querySelector('#video');
  const image = document.querySelector('#image');
  const mode = document.querySelector('#mode');
  const status = document.querySelector('#status');
  const fullscreen = document.querySelector('#fullscreen');
  let stopCurrent;

  function start() {
    stopCurrent?.();
    if (document.hidden) return;
    const runtime = new AbortController();
    const {signal} = runtime;
    const stream = picker.value;
    const supportsJPEG = picker.selectedOptions[0].dataset.source === 'live';
    let timer;
    let stopVideo;
    let frameURL;
    let videoMode;
    video.hidden = false;
    image.hidden = fullscreen.hidden = mode.hidden = true;

    function dropImage() {
      if (frameURL) URL.revokeObjectURL(frameURL);
      frameURL = '';
      image.removeAttribute('src');
      image.hidden = true;
    }

    function showMode(value) {
      mode.textContent = value;
      mode.hidden = false;
      status.textContent = '';
    }

    function reportRetry(info) {
      status.textContent = info.error;
      if (!info.stopped && info.retry_in > 0) timer = setTimeout(start, info.retry_in * 1000);
    }

    function request(path, options = {}) {
      // Rewrite all media URLs to the Ingress mount, including MSE playlist URIs.
      const file = path.split('?')[0];
      return fetch(new URL('media/' + stream + '/' + file, document.baseURI), options);
    }

    async function jpeg() {
      video.hidden = true;
      fullscreen.hidden = false;
      status.textContent = 'Memuat pratinjau JPEG…';
      let lastFrame = Date.now();
      try {
        while (!signal.aborted) {
          const response = await request('frame.jpg', {signal});
          if (response.status === 200) {
            const frame = await response.blob();
            if (signal.aborted) return;
            dropImage();
            frameURL = URL.createObjectURL(frame);
            image.src = frameURL;
            image.hidden = false;
            lastFrame = Date.now();
            showMode('JPEG');
          } else if (response.status !== 204 || Date.now() - lastFrame >= 18000) {
            const result = await response.json().catch(() => ({}));
            if (signal.aborted) return;
            if (result.live_retry) reportRetry(result);
            else status.textContent = result.error || 'Pratinjau JPEG belum tersedia.';
            return;
          }
          await new Promise(resolve => setTimeout(resolve, 300));
        }
      } catch {
        if (!signal.aborted) status.textContent = 'Koneksi ke MAXsi NVR terputus.';
      }
    }

    stopVideo = playLiveStream(video, status, {
      id: stream, fetchStream: request, mseTimeout: 18000,
      onMode: value => { videoMode = value; },
      onPlaying: () => showMode(videoMode === 'webrtc' ? 'RTC' : 'MSE'),
      onFailure: error => {
        if (signal.aborted) return true;
        stopVideo?.();
        stopVideo = null;
        mode.hidden = true;
        if (error.liveRetry) reportRetry(error.liveRetry);
        else if (supportsJPEG && ![401, 403, 404, 409].includes(error.status)) jpeg();
        else status.textContent = error.message || 'Siaran MAXsi NVR tidak tersedia.';
        return true;
      }
    });
    stopCurrent = () => {
      runtime.abort();
      stopVideo?.();
      clearTimeout(timer);
      dropImage();
    };
  }

  fullscreen.onclick = () => document.querySelector('#picture').requestFullscreen().catch(() => {});
  picker.addEventListener('change', start);
  document.addEventListener('visibilitychange', start);
  window.addEventListener('pagehide', () => stopCurrent?.());
  window.addEventListener('pageshow', event => { if (event.persisted) start(); });
  start();
})();
