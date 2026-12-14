import assert from 'node:assert/strict';
import { once } from 'node:events';
import { createServer } from 'node:http';
import test from 'node:test';
import { startBridge } from './bridge.mjs';

const key = 'test-bridge-key-with-at-least-32-characters';

test('uses the PCL session key and only exposes the compatibility catalog and chat', async (t) => {
  const sse = 'data: {"choices":[{"delta":{"content":"OK"}}]}\n\ndata: [DONE]\n\n';
  const calls = [];
  const fakePCL = createServer(async (req, res) => {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    calls.push({ url: req.url, headers: req.headers, body: JSON.parse(Buffer.concat(chunks)) });
    res.writeHead(200, { 'content-type': 'text/event-stream', 'set-cookie': 'private=1' });
    res.end(sse);
  }).listen(0, '127.0.0.1');
  t.after(() => fakePCL.close());
  await once(fakePCL, 'listening');

  const portProbe = createServer().listen(0, '127.0.0.1');
  await once(portProbe, 'listening');
  const port = portProbe.address().port;
  await new Promise((resolve) => portProbe.close(resolve));
  const bridge = startBridge({
    PHANTHY_CPA_KEY: key,
    PHANTHY_CPA_PORT: String(port),
    OPENCODE_CONFIG_CONTENT: JSON.stringify({ provider: {
      compat: {
        npm: '@ai-sdk/openai-compatible',
        options: { baseURL: `http://127.0.0.1:${fakePCL.address().port}/v1`, apiKey: 'fake-pcl-session-key' },
        models: { 'available-model': {} },
      },
      openai: { npm: '@ai-sdk/openai', models: { 'other-wire-format': {} } },
    } }),
  });
  t.after(() => bridge.close());
  await once(bridge, 'listening');

  const base = `http://127.0.0.1:${port}`;
  const headers = { authorization: `Bearer ${key}` };
  assert.equal((await fetch(`${base}/v1/models`)).status, 401);
  const catalog = await (await fetch(`${base}/v1/models`, { headers })).json();
  assert.deepEqual(catalog.data.map((model) => model.id), ['available-model']);
  assert.equal((await fetch(`${base}/api/oauth/profile`, { headers })).status, 404);

  const chat = (model) => fetch(`${base}/v1/chat/completions`, {
    method: 'POST', headers, body: JSON.stringify({ model, stream: true, messages: [] }),
  });
  assert.equal((await chat('other-wire-format')).status, 404);
  assert.equal(calls.length, 0);
  const response = await chat('available-model');
  assert.equal(response.status, 200);
  assert.equal(response.headers.get('content-type'), 'text/event-stream');
  assert.equal(response.headers.get('set-cookie'), null);
  assert.equal(await response.text(), sse);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, '/v1/chat/completions');
  assert.equal(calls[0].headers.authorization, 'Bearer fake-pcl-session-key');
  assert.deepEqual(calls[0].body, { model: 'available-model', stream: true, messages: [] });
});
