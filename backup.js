(() => {
  const download = document.querySelector('#backup-download');
  const form = document.querySelector('#backup-restore');
  const file = document.querySelector('#backup-file');
  const apply = document.querySelector('#backup-apply');
  const status = document.querySelector('#backup-status');

  function show(message) {
    status.textContent = message;
    status.hidden = !message;
  }

  async function check(response, fallback) {
    if (response.status === 401) {
      location.reload();
      throw new Error(tr('Silakan masuk kembali.'));
    }
    if (!response.ok) {
      const data = await response.json().catch(() => ({}));
      throw new Error(tr(data.error) || fallback);
    }
  }

  download.addEventListener('click', async () => {
    download.disabled = apply.disabled = true;
    show(tr('Menyiapkan backup…'));
    try {
      const response = await fetch('/api/backup', {headers: {'X-CCTV-Token': token}});
      await check(response, tr('Backup tidak dapat diunduh.'));
      const url = URL.createObjectURL(await response.blob());
      const link = document.createElement('a');
      link.href = url;
      link.download = response.headers.get('Content-Disposition')?.match(/filename="([^"]+)"/)?.[1] || 'maxsi-nvr-backup.json';
      document.body.append(link);
      link.click();
      link.remove();
      setTimeout(() => URL.revokeObjectURL(url), 60000);
      show(tr('Backup siap disimpan.'));
    } catch (error) {
      show(error.message);
    } finally {
      download.disabled = apply.disabled = false;
    }
  });

  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (apply.disabled || !file.files.length) return;
    if (!window.confirm(tr('Ganti kamera, akun, pengaturan disk, dan kunci berbagi dengan isi backup? MAXsi NVR akan memulai ulang dengan semua kamera OFF.'))) return;
    download.disabled = apply.disabled = file.disabled = true;
    show(tr('Memulihkan konfigurasi…'));
    let restored = false;
    try {
      const response = await fetch('/api/backup/restore', {
        method: 'POST', headers: {'Content-Type': 'application/json', 'X-CCTV-Token': token}, body: file.files[0]
      });
      await check(response, tr('Konfigurasi tidak dapat dipulihkan.'));
      restored = true;
      show(tr('Konfigurasi dipulihkan. Menunggu MAXsi NVR menyala kembali…'));
      for (let attempt = 0; attempt < 20; attempt++) {
        await new Promise(resolve => setTimeout(resolve, 1500));
        const response = await fetch('/api/status').catch(() => null);
        if (response?.status === 401) {
          location.reload();
          return;
        }
      }
      show(tr('Konfigurasi tersimpan. Muat ulang halaman saat MAXsi NVR sudah aktif.'));
    } catch (error) {
      show(error.message);
    } finally {
      if (!restored) download.disabled = apply.disabled = file.disabled = false;
    }
  });
})();
