const pageSize = 6;
const text = {
  all: ["All cameras", "Semua kamera"],
  ungrouped: ["Ungrouped", "Tanpa grup"],
  previous: ["Previous", "Sebelumnya"],
  next: ["Next", "Berikutnya"],
  group: ["Camera group", "Grup kamera"],
  full: ["Full screen", "Layar penuh"],
  exit: ["Exit full screen", "Keluar dari layar penuh"],
  loading: ["Loading cameras…", "Memuat kamera…"],
  empty: ["No cameras", "Belum ada kamera"],
  missing: ["Camera group not found", "Grup kamera tidak ditemukan"],
  failed: ["Could not load MAXsi NVR cameras", "Daftar kamera MAXsi NVR tidak dapat dimuat"],
  retry: ["Try again", "Coba lagi"],
  focus: ["Make main camera", "Jadikan kamera utama"]
};

class MaxsiNvrLiveAll extends HTMLElement {
  constructor() {
    super();
    this.attachShadow({mode: "open"}).innerHTML = `
      <style>
        :host { display: block; min-width: 0; }
        :host(:fullscreen) { overflow: hidden; background: var(--primary-background-color, #0b111b); }
        ha-card { display: block; container-type: inline-size; padding: clamp(6px, 1.2vw, 14px); }
        :host(:fullscreen) ha-card { display: flex; flex-direction: column; height: 100%;
          box-sizing: border-box; border: 0; box-shadow: none; }
        .toolbar { display: flex; flex: none; align-items: center; justify-content: space-between;
          flex-wrap: wrap; gap: 6px; margin-top: 8px; }
        .toolbar select, .group-label { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; }
        .actions, nav { display: flex; align-items: center; flex-wrap: wrap; gap: 4px; }
        output { min-width: 3em; text-align: center; font-variant-numeric: tabular-nums; }
        button, select { border: 1px solid var(--divider-color, #566070); border-radius: 7px;
          background: var(--card-background-color, #182334); color: var(--primary-text-color, #f4f7fc);
          padding: 6px 8px; font: inherit; }
        button { cursor: pointer; }
        button:disabled { opacity: .45; cursor: default; }
        .status { margin: 8px 0; color: var(--secondary-text-color, #aab7cc); }
        .status:empty, [hidden] { display: none !important; }
        .tiles { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr));
          grid-auto-rows: clamp(112px, 17cqi, 255px); gap: clamp(5px, 1cqi, 12px); }
        :host(:fullscreen) .tiles[data-count] { flex: 1 1 0; min-height: 0;
          grid-template-rows: none; grid-auto-rows: minmax(0, 1fr); }
        .tile { position: relative; order: var(--maxsi-tile-order, 0); overflow: hidden; min-width: 0; border-radius: 9px; }
        .tile.featured { grid-column: span 2; }
        .tiles[data-count="1"] { grid-auto-rows: clamp(150px, 56cqi, 76dvh); }
        .tiles[data-count="1"] .featured { grid-column: 1 / -1; }
        .tiles:is([data-count="3"], [data-count="4"], [data-count="5"], [data-count="6"]) .featured { grid-row: span 2; }
        maxsi-nvr-card { display: block; height: 100%; --maxsi-picture-height: 100%; --maxsi-picture-ratio: auto; }
        .offline { display: grid; place-content: center; gap: 4px; height: 100%; padding: 8px;
          text-align: center; background: var(--secondary-background-color, #101925); overflow-wrap: anywhere; }
        .offline span { color: var(--secondary-text-color, #aab7cc); font-size: .8rem; }
        .promote { position: absolute; z-index: 1; inset: 0 0 54px; border: 0; padding: 0; background: transparent; cursor: zoom-in; }
        .tile:has(.offline) .promote { inset-block-end: 0; }
        :focus-visible { outline: 2px solid var(--primary-color, #43d4af); outline-offset: -2px; }
        .promote:focus-visible + maxsi-nvr-card { --maxsi-overlay-opacity: 1; }
        @media (hover: hover) and (pointer: fine) {
          .tile:hover maxsi-nvr-card { --maxsi-overlay-opacity: 1; }
        }
        @container (width <= 650px) {
          .tiles { grid-template-columns: repeat(2, minmax(0, 1fr)); grid-auto-rows: clamp(100px, 28cqi, 185px); }
          .tiles:not([data-count="1"]) { grid-template-rows: clamp(145px, 52cqi, 300px); }
          .tiles:is([data-count="3"], [data-count="4"], [data-count="5"], [data-count="6"]) .featured { grid-row: span 1; }
        }
        @media (max-width: 767px), (hover: none) and (pointer: coarse) {
          .tiles[data-count] {
            grid-template-columns: minmax(0, 1fr); grid-template-rows: none;
            grid-auto-rows: min(56.25cqi, 72dvh); align-content: start; gap: 8px;
          }
          :host(:fullscreen) .tiles[data-count] {
            grid-auto-rows: min(56.25cqi, 72dvh); overflow: hidden auto;
          }
          .tiles .tile, .tiles .tile.featured {
            grid-column: auto; grid-row: auto; order: 0; min-height: 0;
          }
          .tiles .promote { display: none; }
        }
      </style>
      <ha-card>
        <p class="status" role="status"></p>
        <button type="button" class="retry" hidden></button>
        <div class="tiles"></div>
        <footer class="toolbar">
          <select class="groups"></select>
          <strong class="group-label" hidden></strong>
          <div class="actions">
            <nav hidden>
              <button type="button" class="previous">‹</button>
              <output aria-live="polite"></output>
              <button type="button" class="next">›</button>
            </nav>
            <button type="button" class="fullscreen" hidden></button>
          </div>
        </footer>
      </ha-card>`;
    const find = selector => this.shadowRoot.querySelector(selector);
    this._ui = {
      groups: find(".groups"), groupLabel: find(".group-label"), pages: find("nav"),
      previous: find(".previous"), next: find(".next"), page: find("output"),
      fullscreen: find(".fullscreen"), status: find(".status"), retry: find(".retry"), tiles: find(".tiles")
    };
    this._selection = "*";
    this._page = 0;
    this._cards = [];
    this._ui.groups.onchange = () => {
      this._selection = this._ui.groups.value;
      this._page = 0;
      this._render();
    };
    this._ui.previous.onclick = () => {
      this._page--;
      this._render();
    };
    this._ui.next.onclick = () => {
      this._page++;
      this._render();
    };
    this._ui.retry.onclick = () => this._load();
    this._ui.fullscreen.onclick = async () => {
      try {
        if (this.matches(":fullscreen")) await document.exitFullscreen();
        else await this.requestFullscreen();
      } catch {
        this._ui.fullscreen.hidden = true;
      }
    };
    this.addEventListener("fullscreenchange", () => this._fullscreenLabel());
  }

  setConfig(config) {
    if (config.group !== undefined && typeof config.group !== "string") throw new Error("Group must be a name.");
    this._configuredGroup = config.group?.trim().toLowerCase() || "";
    this._selection = "*";
    this._page = 0;
    if (this._cameras) this._render();
  }

  set hass(hass) {
    const first = !this._hass;
    this._hass = hass;
    for (const card of this._cards) card.hass = hass;
    if (first) this._load();
  }

  connectedCallback() {
    this._load();
    this._poll = setInterval(() => this._load(), 30000);
  }

  disconnectedCallback() {
    clearInterval(this._poll);
    this._request?.abort();
    this._request = null;
  }

  getCardSize() {
    return 8;
  }

  getGridOptions() {
    return {columns: "full", rows: "auto"};
  }

  _label(key) {
    return text[key][this._hass?.language?.split("-")[0] === "id" ? 1 : 0];
  }

  _fullscreenLabel() {
    this._ui.fullscreen.textContent = this._label(this.matches(":fullscreen") ? "exit" : "full");
  }

  async _load() {
    if (!this.isConnected || !this._hass || this._request || document.hidden) return;
    const request = new AbortController();
    this._request = request;
    if (!this._cameras) this._ui.status.textContent = this._label("loading");
    try {
      const response = await this._hass.fetchWithAuth("/api/maxsi_nvr/detections/cameras", {
        signal: request.signal, headers: {}
      });
      if (!response.ok) {
        const details = await response.json().catch(() => ({}));
        request.signal.throwIfAborted();
        this._showLoadError(details.error || this._label("failed"));
        return;
      }
      const {cameras} = await response.json();
      request.signal.throwIfAborted();
      const names = new Intl.Collator(this._hass.language, {numeric: true, sensitivity: "base"});
      this._cameras = cameras.sort((a, b) =>
        (a.live_order || Infinity) - (b.live_order || Infinity) || names.compare(a.label, b.label) || names.compare(a.id, b.id)
      );
      this._ui.retry.hidden = true;
      this._render();
    } catch {
      if (request.signal.aborted) return;
      this._showLoadError(this._label("failed"));
    } finally {
      if (this._request === request) this._request = null;
    }
  }

  _showLoadError(message) {
    this._ui.status.textContent = message;
    this._ui.retry.textContent = this._label("retry");
    this._ui.retry.hidden = false;
  }

  _render() {
    const ui = this._ui;
    const groups = new Map(this._cameras.map(camera =>
      [camera.group || "", camera.group_label || camera.group || this._label("ungrouped")]
    ));
    if (!groups.has(this._selection)) this._selection = "*";
    const fixed = [...groups].find(([id, label]) => this._configuredGroup &&
      (id.toLowerCase() === this._configuredGroup || label.toLowerCase() === this._configuredGroup));
    const selection = this._configuredGroup ? fixed?.[0] : this._selection;
    ui.groups.hidden = Boolean(this._configuredGroup) || groups.size <= 1;
    ui.groups.setAttribute("aria-label", this._label("group"));
    ui.groups.replaceChildren(new Option(this._label("all"), "*"), ...[...groups].map(([id, label]) => new Option(label, id)));
    ui.groups.value = this._selection;
    ui.groupLabel.hidden = !fixed;
    ui.groupLabel.textContent = fixed?.[1] || "";
    ui.fullscreen.hidden = !document.fullscreenEnabled || typeof this.requestFullscreen !== "function";
    this._fullscreenLabel();

    const cameras = selection === "*" ? this._cameras : this._cameras.filter(camera => (camera.group || "") === selection);
    const count = Math.ceil(cameras.length / pageSize);
    this._page = Math.max(0, Math.min(this._page, count - 1));
    ui.pages.hidden = count <= 1;
    for (const key of ["previous", "next"]) {
      ui[key].setAttribute("aria-label", this._label(key));
      ui[key].title = this._label(key);
    }
    ui.previous.disabled = this._page === 0;
    ui.next.disabled = this._page + 1 >= count;
    ui.page.textContent = count ? (this._page + 1) + " / " + count : "";
    ui.status.textContent = selection === undefined ? this._label("missing") : cameras.length ? "" : this._label("empty");
    const visible = cameras.slice(this._page * pageSize, (this._page + 1) * pageSize);
    const layout = JSON.stringify(visible.map(camera => [camera.id, camera.label, camera.live, camera.live_enabled]));
    if (this._layout === layout) return;
    this._layout = layout;
    this._cards = [];
    ui.tiles.dataset.count = visible.length;
    ui.tiles.replaceChildren(...visible.map((camera, index) => this._tile(camera, index)));
    ui.tiles.scrollTop = 0;
    this._feature(0);
  }

  _feature(index) {
    const grid = this._ui.tiles;
    const tile = grid.children[index];
    const previous = grid.querySelector(".featured");
    if (!tile || tile === previous) return;
    if (previous) {
      previous.style.setProperty("--maxsi-tile-order", tile.style.getPropertyValue("--maxsi-tile-order"));
      previous.classList.remove("featured");
      previous.querySelector(".promote").hidden = false;
    }
    tile.style.setProperty("--maxsi-tile-order", "0");
    tile.classList.add("featured");
    tile.querySelector(".promote").hidden = true;
  }

  _tile(camera, index) {
    const tile = document.createElement("article");
    tile.className = "tile";
    tile.style.setProperty("--maxsi-tile-order", index);
    tile.setAttribute("aria-label", camera.label);
    tile.tabIndex = -1;
    const promote = document.createElement("button");
    promote.type = "button";
    promote.className = "promote";
    promote.setAttribute("aria-label", this._label("focus") + " · " + camera.label);
    promote.onclick = event => {
      this._feature(index);
      if (event.detail === 0) tile.focus({preventScroll: true});
    };
    tile.append(promote);
    if (camera.live_enabled) {
      const player = document.createElement("maxsi-nvr-card");
      player.setConfig({stream: camera.live, title: camera.label});
      player.hass = this._hass;
      this._cards.push(player);
      tile.append(player);
    } else {
      const status = document.createElement("div");
      status.className = "offline";
      const title = document.createElement("strong");
      title.textContent = camera.label;
      const off = document.createElement("span");
      off.textContent = "Live OFF";
      status.append(title, off);
      tile.append(status);
    }
    return tile;
  }
}

if (!customElements.get("maxsi-nvr-liveall")) {
  customElements.define("maxsi-nvr-liveall", MaxsiNvrLiveAll);
  window.customCards = window.customCards || [];
  window.customCards.push({
    type: "maxsi-nvr-liveall",
    name: "MAXsi NVR Live Grid",
    description: "Show live cameras from all groups or one named group."
  });
}
