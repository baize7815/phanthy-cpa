const provider = 'phanthy-bridge';
const byId = (id) => document.getElementById(id);
const status = byId('status');
let state = '';

async function request(path, body) {
  const key = byId('key').value.trim();
  if (!key) throw new Error('请输入 CPA 管理密钥。');
  const response = await fetch('/v8/management/oauth/' + path, {
    method: body ? 'POST' : 'GET',
    headers: { 'Authorization': 'Bearer ' + key, 'Content-Type': 'application/json' },
    body: body && JSON.stringify(body),
    redirect: 'error',
  });
  const result = await response.json();
  if (!response.ok || result.status === 'error') {
    throw new Error(result.error || 'CPA 返回 HTTP ' + response.status);
  }
  return result;
}

function getCallback(value) {
  const callback = new URL(value);
  if (callback.protocol !== 'http:' || callback.hostname !== '127.0.0.1' || callback.pathname !== '/oauth/callback') {
    throw new Error('请复制 Phanthy 授权后跳转的完整回调 URL。');
  }
  return [callback.searchParams.get('code'), callback.searchParams.get('state')];
}

byId('start').onclick = async () => {
  byId('start').disabled = true;
  byId('authorize').hidden = true;
  state = '';
  try {
    const response = await request('auth-url?provider=' + provider);
    const url = new URL(response.url);
    if (url.origin !== 'https://code.phanthy.com' || url.pathname !== '/oauth/authorize') {
      throw new Error('CPA 没有返回 Phanthy 官方授权页，请先更新插件。');
    }
    state = response.state;
    byId('link').href = url.href;
    byId('authorize').hidden = false;
    status.textContent = '请打开授权链接并完成 Phanthy 登录。';
  } catch (error) {
    status.textContent = error.message;
  } finally {
    byId('start').disabled = false;
  }
};

byId('finish').onclick = async () => {
  byId('start').disabled = true;
  byId('finish').disabled = true;
  try {
    const [code, incomingState] = getCallback(byId('result').value.trim());
    if (!code || !state || incomingState !== state) throw new Error('授权结果与本次登录不匹配。');
    await request('callback', { provider, code, state });
    byId('result').value = '';
    status.textContent = '等待 Phanthy 加载模型，CPA 将保存账号。';
    for (let i = 0; i < 45; i++) {
      const result = await request('status?state=' + encodeURIComponent(state));
      if (result.status === 'ok') {
        byId('authorize').hidden = true;
        status.textContent = '账号已保存。请刷新 CPA 的凭证文件和模型列表。';
        return;
      }
      await new Promise((resolve) => setTimeout(resolve, 1500));
    }
    throw new Error('等待模型目录超时，请检查 Phanthy 套餐和 CPA 服务器网络。');
  } catch (error) {
    status.textContent = error.message;
  } finally {
    byId('start').disabled = false;
    byId('finish').disabled = false;
  }
};
