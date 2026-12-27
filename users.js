(() => {
  const panel = document.querySelector('#users-panel');
  const list = document.querySelector('#users-list');
  const status = document.querySelector('#users-status');
  const dialog = document.querySelector('#user-dialog');
  const form = document.querySelector('#user-form');
  const groupField = document.querySelector('#user-group-field');
  const groups = document.querySelector('#user-groups');
  const error = document.querySelector('#user-error');
  const cancel = document.querySelector('#user-cancel');
  const submit = form.querySelector('button[type=submit]');
  let editing = null;
  let saving = false;

  function showError(message) {
    error.textContent = message;
    error.hidden = !message;
  }

  function showForm(account = null) {
    editing = account;
    form.reset();
    showError('');
    form.elements.username.value = account?.username || '';
    form.elements.username.readOnly = Boolean(account);
    form.elements.password.required = !account;
    form.elements.password.placeholder = account ? tr('Isi untuk mengganti kata sandi') : '';
    form.elements.role.value = account?.superadmin ? 'superadmin' : 'group';
    form.elements.disabled.checked = Boolean(account?.disabled);
    document.querySelector('#user-dialog-heading').textContent = account ? tr('Edit pengguna') : tr('Tambah pengguna');
    const choices = new Map([['', tr('Tanpa grup')]]);
    for (const camera of cameraList || []) {
      if (camera.group) choices.set(camera.group, camera.group_label || camera.group);
    }
    const selected = new Set();
    for (const group of account?.groups || []) {
      if (!choices.has(group.id)) choices.set(group.id, group.label);
      selected.add(group.id);
    }
    groups.replaceChildren(...[...choices].map(([id, name]) => {
      const label = document.createElement('label');
      label.className = 'user-checkbox';
      const checkbox = document.createElement('input');
      checkbox.type = 'checkbox';
      checkbox.value = id;
      checkbox.checked = selected.has(id);
      label.append(checkbox, document.createTextNode(name));
      return label;
    }));
    groupField.hidden = form.elements.role.value === 'superadmin';
    dialog.showModal();
  }

  async function loadUsers() {
    status.textContent = tr('Memuat pengguna…');
    status.hidden = false;
    try {
      const response = await fetch('/api/users');
      if (response.status === 401) return location.reload();
      const data = await response.json();
      if (!response.ok) throw new Error(tr(data.error));
      list.replaceChildren(...data.map(account => {
        const row = document.createElement('li');
        const info = document.createElement('div');
        const name = document.createElement('strong');
        name.textContent = account.username;
        const details = document.createElement('p');
        const scope = account.superadmin ? 'Superadmin' : account.groups.map(group => group.label).join(', ');
        details.textContent = account.disabled ? scope + tr(' · Nonaktif') : scope;
        info.append(name, details);
        const edit = document.createElement('button');
        edit.type = 'button';
        edit.textContent = 'Edit';
        edit.setAttribute('aria-label', tr('Edit pengguna ') + account.username);
        edit.onclick = () => showForm(account);
        row.append(info, edit);
        return row;
      }));
      status.hidden = true;
    } catch (failure) {
      status.textContent = failure.message || tr('Pengguna tidak dapat dimuat.');
    }
  }

  document.addEventListener('dashboard-panel-changed', () => {
    if (!panel.hidden) loadUsers();
  });
  document.querySelector('#add-user').onclick = () => showForm();
  form.elements.role.onchange = () => { groupField.hidden = form.elements.role.value === 'superadmin'; };
  cancel.onclick = () => dialog.close();
  dialog.addEventListener('cancel', event => {
    if (saving) event.preventDefault();
  });
  dialog.addEventListener('close', () => form.reset());
  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (saving) return;
    showError('');
    const id = editing?.id;
    const payload = {
      username: form.elements.username.value,
      password: form.elements.password.value,
      superadmin: form.elements.role.value === 'superadmin',
      disabled: form.elements.disabled.checked,
      groups: [...groups.querySelectorAll('input:checked')].map(input => input.value)
    };
    if (!payload.superadmin && !payload.groups.length) {
      showError(tr('Pilih minimal satu grup kamera.'));
      return;
    }
    saving = submit.disabled = cancel.disabled = true;
    try {
      const response = await fetch(id ? '/api/users/' + id : '/api/users', {
        method: id ? 'PATCH' : 'POST',
        headers: {'Content-Type': 'application/json', 'X-CCTV-Token': token},
        body: JSON.stringify(payload)
      });
      if (response.status === 401) return location.reload();
      if (!response.ok) throw new Error(tr((await response.json()).error));
      dialog.close();
      await loadUsers();
    } catch (failure) {
      showError(failure.message || tr('Pengguna tidak dapat disimpan.'));
    } finally {
      saving = submit.disabled = cancel.disabled = false;
    }
  });
})();
