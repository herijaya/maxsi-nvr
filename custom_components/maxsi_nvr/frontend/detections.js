const endpoint = "/api/maxsi_nvr/detections";
const objects = {
  0: ["Person", "Manusia"], 1: ["Bicycle", "Sepeda"], 2: ["Car", "Mobil"],
  3: ["Motorcycle", "Motor"], 5: ["Bus", "Bus"], 7: ["Truck", "Truk"],
  15: ["Cat", "Kucing"], 16: ["Dog", "Anjing"]
};
const labels = [
  ["Detection history", "Riwayat deteksi"], ["All cameras", "Semua kamera"],
  ["All objects", "Semua objek"], ["Camera", "Kamera"], ["Object", "Objek"],
  ["Date", "Tanggal"], ["Previous", "Sebelumnya"], ["Next", "Berikutnya"],
  ["Page", "Halaman"], ["Refresh", "Muat ulang"], ["No detections", "Belum ada deteksi"],
  ["Loading…", "Memuat…"], ["History unavailable", "Riwayat tidak tersedia"],
  ["Close", "Tutup"], ["Snapshot unavailable", "Foto tidak tersedia"],
  ["Full screen", "Layar penuh"], ["Exit full screen", "Keluar dari layar penuh"]
];

class MaxsiNvrDetections extends HTMLElement {
  constructor() {
    super();
    this.attachShadow({mode: "open"}).innerHTML = `
      <style>
        :host { display: block; min-width: 0; }
        :host(:fullscreen) { overflow-y: auto; background: var(--primary-background-color, #0b111b); }
        ha-card { display: block; container-type: inline-size; padding: 16px; }
        :host(:fullscreen) ha-card { max-width: 1440px; margin: 0 auto; border: 0; }
        .heading { display: flex; align-items: center; justify-content: space-between;
          flex-wrap: wrap; gap: 8px; margin-top: 12px; }
        h2 { margin: 0; font-size: 1.12rem; }
        .toolbar, .pages { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
        .toolbar { margin: 12px 0; }
        button, select, input { border: 1px solid var(--divider-color, #566070);
          border-radius: 7px; background: var(--card-background-color, #182334);
          color: var(--primary-text-color, #f4f7fc); padding: 7px 9px; font: inherit; }
        button { cursor: pointer; }
        button:disabled { opacity: .5; cursor: default; }
        :focus-visible { outline: 2px solid var(--primary-color, #45caaa); outline-offset: 2px; }
        .photos { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 10px; }
        @container (width < 270px) {
          .photos { grid-template-columns: minmax(0, 1fr); }
        }
        @container (width >= 560px) {
          .photos { grid-template-columns: repeat(3, minmax(0, 1fr)); }
        }
        @container (width >= 900px) {
          .photos { grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 14px; }
        }
        .photo { padding: 0; overflow: hidden; text-align: start; min-width: 0; }
        .photo img { width: 100%; display: block; aspect-ratio: 16 / 9; object-fit: contain; background: #070b10; }
        .photo strong, .photo time { display: block; margin: 5px 8px; overflow-wrap: anywhere; }
        .photo time, .status { color: var(--secondary-text-color, #aab7cc); font-size: .8rem; }
        .status:empty, [hidden] { display: none !important; }
        .pages { justify-content: center; margin-top: 12px; }
        dialog { width: min(1120px, calc(100% - 32px)); box-sizing: border-box; border: 0;
          border-radius: 10px; color: var(--primary-text-color, #f4f7fc);
          background: var(--card-background-color, #182334); }
        dialog::backdrop { background: #000b; }
        dialog img { display: block; width: 100%; max-height: 74dvh; object-fit: contain; margin-top: 12px; }
        dialog form { display: flex; justify-content: space-between; align-items: center; gap: 8px; }
      </style>
      <ha-card>
        <div class="toolbar">
          <select name="camera"></select>
          <select name="object"></select>
          <input name="date" type="date">
          <button type="button" class="refresh"></button>
        </div>
        <p class="status" role="status"></p>
        <div class="photos"></div>
        <div class="pages" hidden>
          <button type="button" class="previous"></button>
          <output aria-live="polite"></output>
          <button type="button" class="next"></button>
        </div>
        <footer class="heading">
          <h2></h2>
          <button type="button" class="fullscreen" hidden></button>
        </footer>
      </ha-card>
      <dialog aria-labelledby="snapshot-title">
        <form method="dialog"><strong id="snapshot-title"></strong><button autofocus></button></form>
        <img alt="">
      </dialog>`;
    const find = selector => this.shadowRoot.querySelector(selector);
    this._ui = {
      title: find("h2"), camera: find("[name=camera]"), object: find("[name=object]"), date: find("[name=date]"),
      refresh: find(".refresh"), status: find(".status"), photos: find(".photos"), pages: find(".pages"),
      previous: find(".previous"), next: find(".next"), page: find("output"), dialog: find("dialog"),
      caption: find("#snapshot-title"), image: find("dialog img"), close: find("dialog button"),
      fullscreen: find(".fullscreen")
    };
    this._cursors = [null];
    this._page = 0;
    this._urls = [];
    for (const field of [this._ui.camera, this._ui.object, this._ui.date]) {
      field.addEventListener("change", () => this._load(0));
    }
    this._ui.refresh.onclick = () => this._load(0);
    this._ui.previous.onclick = () => this._load(this._page - 1);
    this._ui.next.onclick = () => this._load(this._page + 1);
    this._ui.dialog.addEventListener("close", () => this._ui.image.removeAttribute("src"));
    this._ui.fullscreen.onclick = async () => {
      try {
        if (this.matches(":fullscreen")) await document.exitFullscreen();
        else await this.requestFullscreen();
      } catch {
        this._ui.fullscreen.hidden = true;
      }
    };
    this.addEventListener("fullscreenchange", () => this._updateFullscreen());
  }

  setConfig(config) {
    this._title = config.title;
    this._ui.title.textContent = this._title || this._label(0);
  }

  set hass(hass) {
    this._hass = hass;
    this._connect();
  }

  connectedCallback() {
    this._connect();
  }

  disconnectedCallback() {
    this._lifecycle?.abort();
    this._lifecycle = null;
    this._pageRequest?.abort();
    this._clearPhotos();
  }

  getCardSize() {
    return 6;
  }

  getGridOptions() {
    return {columns: "full", rows: "auto"};
  }

  _updateFullscreen() {
    const expanded = this.matches(":fullscreen");
    this._ui.fullscreen.textContent = this._label(expanded ? 16 : 15);
  }

  _label(index) {
    return labels[index][this._language || 0];
  }

  _connect() {
    if (!this.isConnected || !this._hass || this._lifecycle) return;
    this._lifecycle = new AbortController();
    const {signal} = this._lifecycle;
    this._language = Number(this._hass.language?.split("-")[0] === "id");
    const ui = this._ui;
    ui.title.textContent = this._title || this._label(0);
    ui.fullscreen.hidden = !document.fullscreenEnabled || typeof this.requestFullscreen !== "function";
    this._updateFullscreen();
    ui.camera.replaceChildren(new Option(this._label(1), ""));
    ui.object.replaceChildren(new Option(this._label(2), ""), ...Object.entries(objects).map(
      ([id, names]) => new Option(names[this._language], id)
    ));
    for (const [field, index] of [[ui.camera, 3], [ui.object, 4], [ui.date, 5]]) {
      field.setAttribute("aria-label", this._label(index));
      field.title = this._label(index);
    }
    for (const [button, index] of [[ui.previous, 6], [ui.next, 7], [ui.refresh, 9], [ui.close, 13]]) {
      button.textContent = this._label(index);
    }
    this._get("/cameras", signal).then(response => response.json()).then(({cameras}) => {
      if (signal.aborted) return;
      for (const camera of cameras) ui.camera.add(new Option(camera.label, camera.id));
    }).catch(() => {});
    this._load(0);
  }

  async _get(path, signal) {
    const response = await this._hass.fetchWithAuth(endpoint + path, {signal, headers: {}});
    if (!response.ok) {
      const data = await response.json().catch(() => ({}));
      throw new Error(data.error || this._label(12));
    }
    return response;
  }

  _clearPhotos() {
    if (this._ui.dialog.open) this._ui.dialog.close();
    this._ui.photos.replaceChildren();
    for (const url of this._urls) URL.revokeObjectURL(url);
    this._urls = [];
  }

  async _load(page) {
    if (page < 0 || !this._lifecycle) return;
    if (page === 0) this._cursors = [null];
    const cursor = this._cursors[page];
    if (cursor === undefined) return;
    this._pageRequest?.abort();
    this._pageRequest = new AbortController();
    const {signal} = this._pageRequest;
    const ui = this._ui;
    const query = new URLSearchParams();
    if (ui.camera.value) query.set("camera", ui.camera.value);
    if (ui.object.value) query.set("class", ui.object.value);
    if (ui.date.value) {
      const start = new Date(ui.date.value + "T00:00:00");
      const end = new Date(start);
      end.setDate(end.getDate() + 1);
      query.set("from", start.getTime() / 1000);
      query.set("until", end.getTime() / 1000);
    }
    if (cursor) {
      query.set("before", cursor.timestamp);
      query.set("before_id", cursor.id);
    }
    ui.previous.disabled = ui.next.disabled = true;
    ui.status.textContent = this._label(11);
    this._clearPhotos();
    try {
      const {events, more} = await (await this._get("?" + query, signal)).json();
      signal.throwIfAborted();
      this._page = page;
      this._more = more && events.length > 0;
      this._cursors.length = page + 1;
      if (this._more) this._cursors.push(events.at(-1));
      for (const event of events) this._addPhoto(event, signal);
      ui.status.textContent = events.length ? "" : this._label(10);
      ui.pages.hidden = !page && !this._more;
      ui.page.textContent = this._label(8) + " " + (page + 1);
    } catch (error) {
      if (!signal.aborted) ui.status.textContent = error.message || this._label(12);
    } finally {
      if (!signal.aborted) {
        ui.previous.disabled = this._page === 0;
        ui.next.disabled = !this._more;
      }
    }
  }

  async _addPhoto(event, signal) {
    const button = document.createElement("button");
    button.type = "button";
    button.className = "photo";
    button.disabled = true;
    const image = document.createElement("img");
    image.alt = "";
    const title = document.createElement("strong");
    title.textContent = event.camera + " · " + (objects[event.class_id]?.[this._language] || event.object);
    const when = document.createElement("time");
    const date = new Date(event.timestamp * 1000);
    when.dateTime = date.toISOString();
    when.textContent = new Intl.DateTimeFormat(this._hass.language, {dateStyle: "medium", timeStyle: "short"}).format(date);
    button.append(image, title, when);
    this._ui.photos.append(button);
    try {
      const blob = await (await this._get("/" + encodeURIComponent(event.id) + "/image", signal)).blob();
      signal.throwIfAborted();
      const url = URL.createObjectURL(blob);
      this._urls.push(url);
      image.src = url;
      button.disabled = false;
      button.onclick = () => {
        this._ui.caption.textContent = title.textContent + " · " + when.textContent;
        this._ui.image.alt = title.textContent;
        this._ui.image.src = url;
        this._ui.dialog.showModal();
      };
    } catch {
      if (!signal.aborted) image.alt = this._label(14);
    }
  }
}

if (!customElements.get("maxsi-nvr-detections")) {
  customElements.define("maxsi-nvr-detections", MaxsiNvrDetections);
  window.customCards = window.customCards || [];
  window.customCards.push({
    type: "maxsi-nvr-detections",
    name: "MAXsi NVR Detections",
    description: "Browse detection snapshots from MAXsi NVR."
  });
}
