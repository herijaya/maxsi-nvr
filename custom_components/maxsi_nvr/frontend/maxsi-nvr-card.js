import { playLiveStream } from "./player.js?v=0.2.2";

const modes = { "webrtc,mse": "auto", webrtc: "webrtc", mse: "mse" };

class MaxsiNvrCard extends HTMLElement {
  constructor() {
    super();
    this.attachShadow({ mode: "open" }).innerHTML = `
      <style>
        ha-card { display: block; overflow: hidden; }
        header { display: flex; justify-content: space-between; align-items: center;
          padding: 10px 14px; gap: 8px; font-weight: 600; }
        output { font-size: .75rem; color: var(--secondary-text-color); }
        .picture { position: relative; background: #111; aspect-ratio: 16 / 9; }
        video { display: block; width: 100%; height: 100%; object-fit: contain; }
        .status { position: absolute; left: 0; right: 0; top: 50%;
          transform: translateY(-50%); margin: 0; padding: 0 12px;
          text-align: center; color: white; pointer-events: none; }
      </style>
      <ha-card>
        <header><span></span><output></output></header>
        <div class="picture">
          <video controls muted playsinline aria-label="MAXsi NVR video"></video>
          <p class="status" role="status"></p>
        </div>
      </ha-card>`;
    this._title = this.shadowRoot.querySelector("header span");
    this._modeLabel = this.shadowRoot.querySelector("output");
    this._video = this.shadowRoot.querySelector("video");
    this._status = this.shadowRoot.querySelector(".status");
    this._onVisibility = () => this._syncPlayback();
    this._observer = new IntersectionObserver(([entry]) => {
      this._visible = entry.isIntersecting;
      this._syncPlayback();
    });
  }

  setConfig(config) {
    const stream = typeof config.stream === "string" ? config.stream.trim() : "";
    if (!/^[a-zA-Z0-9][a-zA-Z0-9_-]{0,70}$/.test(stream)) {
      throw new Error("Set stream to a name from the MAXsi NVR integration.");
    }
    const mode = config.mode || "webrtc,mse";
    if (!Object.hasOwn(modes, mode)) {
      throw new Error("Set mode to webrtc,mse, webrtc, or mse.");
    }
    this._stopPlayback();
    this._stream = stream;
    this._mode = modes[mode];
    this._title.textContent = config.title || stream;
    this._syncPlayback();
  }

  set hass(hass) {
    this._hass = hass;
    this._syncPlayback();
  }

  connectedCallback() {
    this._observer.observe(this);
    document.addEventListener("visibilitychange", this._onVisibility);
  }

  disconnectedCallback() {
    this._observer.disconnect();
    this._visible = false;
    document.removeEventListener("visibilitychange", this._onVisibility);
    this._stopPlayback();
  }

  getCardSize() {
    return 4;
  }

  _stopPlayback() {
    clearTimeout(this._retry);
    this._stop?.();
    this._stop = undefined;
    this._modeLabel.textContent = "";
  }

  _syncPlayback() {
    if (!this.isConnected || !this._visible || document.hidden) {
      this._stopPlayback();
      return;
    }
    if (this._stop || !this._hass || !this._stream) return;
    let protocol;
    const endpoint = "/api/maxsi_nvr/stream/" + encodeURIComponent(this._stream) + "/";
    this._stop = playLiveStream(this._video, this._status, {
      id: this._stream,
      mode: this._mode,
      mseTimeout: 18000,
      fetchStream: (resource, options) => this._hass.fetchWithAuth(
        endpoint + resource.split("?", 1)[0],
        // Home Assistant adds Authorization by assigning a property to headers.
        {...options, headers: Object.fromEntries(options.headers)}
      ),
      onMode: mode => { protocol = mode; },
      onPlaying: () => { this._modeLabel.textContent = protocol === "webrtc" ? "WebRTC" : "MSE"; },
      onFailure: error => {
        this._modeLabel.textContent = "";
        this._status.textContent = error.message;
        if (error.liveRetry?.retry_in > 0 && !error.liveRetry.stopped) {
          this._retry = setTimeout(() => {
            this._stopPlayback();
            this._syncPlayback();
          }, error.liveRetry.retry_in * 1000);
        }
        return true;
      }
    });
  }
}

if (!customElements.get("maxsi-nvr-card")) {
  customElements.define("maxsi-nvr-card", MaxsiNvrCard);
  window.customCards = window.customCards || [];
  window.customCards.push({
    type: "maxsi-nvr-card",
    name: "MAXsi NVR",
    description: "Play a named stream from the MAXsi NVR integration."
  });
}
