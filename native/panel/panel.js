const provider = 'phanthy-bridge';
const byId = (id) => document.getElementById(id);
let key = '';
let state = '';
let busy = false;
const openModels = new Set();

function setStatus(message, error = false) {
  byId('status').textContent = message;
  byId('status').classList.toggle('error', error);
}

function applyTheme() {
  let theme;
  try {
    theme = localStorage.getItem('cli-proxy-theme');
  } catch {}
  const dark = theme === 'dark' || ((!theme || theme === 'system' || theme === 'auto') && matchMedia('(prefers-color-scheme: dark)').matches);
  document.documentElement.dataset.theme = dark ? 'dark' : 'light';
}

function managementKey() {
  for (const storage of ['sessionStorage', 'localStorage']) {
    try {
      let raw = window[storage].getItem('cli-proxy-auth');
      if (!raw) continue;
      const encrypted = /^enc::v[12]::/.test(raw);
      if (encrypted) {
        const seed = 'cli-proxy-api-webui::secure-storage|' + location.host +
          (raw.startsWith('enc::v1::') ? '|' + navigator.userAgent : '');
        const seedBytes = new TextEncoder().encode(seed);
        const bytes = Uint8Array.from(atob(raw.slice(9)), c => c.charCodeAt(0));
        raw = new TextDecoder().decode(bytes.map((value, i) => value ^ seedBytes[i % seedBytes.length]));
      }
      const entry = JSON.parse(raw);
      const value = entry?.state?.managementKey ?? entry?.managementKey;
      if (typeof value === 'string' && value.trim()) return value.trim();
    } catch {}
  }
  return '';
}

async function request(path, body) {
  if (!key) {
    byId('connect').hidden = false;
    throw new Error('请输入 CPA 管理密钥。');
  }
  const response = await fetch('/v8/management/' + path, {
    method: body ? 'POST' : 'GET',
    headers: { Authorization: 'Bearer ' + key, 'Content-Type': 'application/json' },
    body: body && JSON.stringify(body),
    redirect: 'error',
  });
  if (response.status === 401 || response.status === 403) {
    key = '';
    byId('connect').hidden = false;
    throw new Error('请重新连接 CPA 管理面板。');
  }
  const data = await response.json();
  if (!response.ok || data.status === 'error') throw new Error(data.error || 'CPA 返回 HTTP ' + response.status);
  return data;
}

function element(tag, text, className) {
  const node = document.createElement(tag);
  if (text) node.textContent = text;
  if (className) node.className = className;
  return node;
}

function accountRow(account, models) {
  const row = element('article', '', 'row');
  const name = account.name;
  const content = element('div');
  const title = element('strong', account.label || 'Phanthy', 'account-name');
  const failed = ['error', 'unavailable'].includes(account.status);
  title.append(element('span', account.disabled ? '已停用' : failed ? '需检查' : '已启用',
    'state' + (account.disabled ? ' inactive' : failed ? ' error' : '')));
  content.append(title, element('p', models === null ? '模型目录暂不可读' : models.length + ' 个模型', 'caption'));
  const list = element('ul', '', 'models');
  for (const model of models || []) list.append(element('li', model.display_name || model.id));
  list.hidden = !openModels.has(name);
  content.append(list);
  const actions = element('div', '', 'account-actions');
  if (models?.length) {
    const show = element('button', list.hidden ? '查看模型' : '收起模型', 'small');
    show.type = 'button';
    show.setAttribute('aria-expanded', String(!list.hidden));
    show.onclick = () => {
      list.hidden = !list.hidden;
      if (list.hidden) openModels.delete(name);
      else openModels.add(name);
      show.textContent = list.hidden ? '查看模型' : '收起模型';
      show.setAttribute('aria-expanded', String(!list.hidden));
    };
    actions.append(show);
  }
  const refresh = element('button', '刷新模型', 'small');
  refresh.type = 'button';
  refresh.onclick = async () => {
    refresh.disabled = true;
    setStatus('正在获取 ' + (account.label || 'Phanthy') + ' 的最新模型…');
    try {
      await request('credentials/refresh', { name });
      await load();
    } catch (error) {
      setStatus(error.message, true);
    } finally {
      refresh.disabled = false;
    }
  };
  actions.append(refresh);
  row.append(content, actions);
  return row;
}

async function load() {
  byId('reload').disabled = true;
  try {
    const { files = [] } = await request('credentials');
    const accounts = files.filter(file => (file.provider || file.type) === provider);
    const catalogs = await Promise.allSettled(accounts.map(account =>
      request('credentials/models?name=' + encodeURIComponent(account.name))));
    const ids = new Set();
    const rows = accounts.map((account, i) => {
      const models = catalogs[i].status === 'fulfilled' ? catalogs[i].value.models || [] : null;
      for (const model of models || []) ids.add(model.id);
      return accountRow(account, models);
    });
    byId('total').textContent = accounts.length;
    byId('active').textContent = accounts.filter(account => !account.disabled).length;
    byId('models').textContent = catalogs.some(result => result.status === 'rejected') ? '—' : ids.size;
    byId('accounts').replaceChildren(...(rows.length ? rows : [element('p', '暂无账号，点击右上角「添加账号」。')]));
    byId('connect').hidden = true;
    setStatus(catalogs.some(result => result.status === 'rejected') ? '部分账号模型读取失败。' : '');
  } catch (error) {
    byId('accounts').replaceChildren(element('p', '暂无法显示账号列表。'));
    setStatus(error.message, true);
  } finally {
    byId('reload').disabled = false;
  }
}

function getCallback(value) {
  const url = new URL(value);
  if (url.protocol !== 'http:' || url.hostname !== '127.0.0.1' || url.pathname !== '/oauth/callback') {
    throw new Error('请复制 Phanthy 授权后跳转的完整回调 URL。');
  }
  return [url.searchParams.get('code'), url.searchParams.get('state')];
}

byId('reload').onclick = load;
byId('connect-button').onclick = () => {
  key = byId('key').value.trim();
  byId('key').value = '';
  void load();
};
byId('key').onkeydown = (event) => {
  if (event.key === 'Enter') byId('connect-button').click();
};
byId('cancel').onclick = () => {
  byId('authorize').hidden = true;
  byId('result').value = '';
  state = '';
};

byId('start').onclick = async () => {
  if (busy) return;
  byId('start').disabled = true;
  byId('authorize').hidden = true;
  state = '';
  try {
    const response = await request('oauth/auth-url?provider=' + provider);
    const url = new URL(response.url);
    if (url.origin !== 'https://code.phanthy.com' || url.pathname !== '/oauth/authorize') {
      throw new Error('CPA 没有返回 Phanthy 官方授权页，请检查插件版本。');
    }
    state = response.state;
    byId('link').href = url.href;
    byId('authorize').hidden = false;
    setStatus('打开授权链接，完成 Phanthy 登录后回填。');
  } catch (error) {
    setStatus(error.message, true);
  } finally {
    byId('start').disabled = false;
  }
};

byId('finish').onclick = async () => {
  if (busy) return;
  busy = true;
  for (const id of ['start', 'finish', 'cancel']) byId(id).disabled = true;
  try {
    const [code, incomingState] = getCallback(byId('result').value.trim());
    if (!code || !state || incomingState !== state) throw new Error('回调链接与本次授权不匹配。');
    await request('oauth/callback', { provider, code, state });
    byId('result').value = '';
    setStatus('正在保存账号和模型目录…');
    for (let i = 0; i < 45; i++) {
      const result = await request('oauth/status?state=' + encodeURIComponent(state));
      if (result.status === 'ok') {
        byId('authorize').hidden = true;
        await load();
        setStatus('账号已保存。');
        return;
      }
      await new Promise(resolve => setTimeout(resolve, 1500));
    }
    throw new Error('授权超时，请重新发起。');
  } catch (error) {
    setStatus(error.message, true);
  } finally {
    busy = false;
    for (const id of ['start', 'finish', 'cancel']) byId(id).disabled = false;
  }
};

applyTheme();
window.addEventListener('storage', event => { if (event.key === 'cli-proxy-theme') applyTheme(); });
matchMedia('(prefers-color-scheme: dark)').addEventListener('change', applyTheme);
key = managementKey();
void load();
