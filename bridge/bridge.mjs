import { timingSafeEqual } from 'node:crypto';
import { createServer, request } from 'node:http';
import { pipeline } from 'node:stream';
import { pathToFileURL } from 'node:url';

const maxBodyBytes = 16 * 1024 * 1024;

function readConfig(env) {
  const secret = env.PHANTHY_CPA_KEY ?? '';
  if (!/^[A-Za-z0-9_-]{32,}$/.test(secret)) {
    throw new Error('PHANTHY_CPA_KEY must contain at least 32 URL-safe characters.');
  }
  const port = Number(env.PHANTHY_CPA_PORT);
  if (!Number.isInteger(port) || port < 1024 || port > 65535) {
    throw new Error('PHANTHY_CPA_PORT must be a port between 1024 and 65535.');
  }
  let provider;
  try {
    ({ provider } = JSON.parse(env.OPENCODE_CONFIG_CONTENT ?? '{}'));
  } catch {
    throw new Error('PCL did not supply a valid OpenCode configuration.');
  }
  const compatible = Object.values(provider ?? {}).find(
    (entry) => entry.npm === '@ai-sdk/openai-compatible',
  );
  if (!compatible || !Object.keys(compatible.models ?? {}).length) {
    throw new Error('PCL did not supply any Chat Completions models for this account.');
  }
  let upstream;
  try {
    upstream = new URL(compatible.options?.baseURL);
  } catch {
    throw new Error('PCL did not supply a valid proxy address.');
  }
  const upstreamKey = compatible.options.apiKey;
  if (upstream.protocol !== 'http:' || upstream.hostname !== '127.0.0.1'
    || !upstream.port || upstream.pathname !== '/v1' || upstream.username
    || upstream.password || upstream.search || upstream.hash
    || typeof upstreamKey !== 'string' || !upstreamKey || upstreamKey === secret) {
    throw new Error('PCL did not supply a loopback proxy with a separate session key.');
  }
  return { secret, port, upstream, upstreamKey, models: Object.keys(compatible.models) };
}

function sendJSON(res, status, value) {
  res.writeHead(status, { 'content-type': 'application/json; charset=utf-8' });
  res.end(JSON.stringify(value));
}

function sendError(res, status, message) {
  sendJSON(res, status, { error: { message } });
}

async function readBody(req) {
  const chunks = [];
  let length = 0;
  for await (const chunk of req.iterator({ destroyOnReturn: false })) {
    length += chunk.length;
    if (length > maxBodyBytes) {
      req.resume();
      return null;
    }
    chunks.push(chunk);
  }
  return Buffer.concat(chunks);
}

export function startBridge(env = process.env) {
  const config = readConfig(env);
  const expected = Buffer.from(`Bearer ${config.secret}`);
  const models = new Set(config.models);
  const server = createServer(async (req, res) => {
    const auth = Buffer.from(req.headers.authorization ?? '');
    if (auth.length !== expected.length || !timingSafeEqual(auth, expected)) {
      req.resume();
      sendError(res, 401, 'Invalid bridge API key.');
      return;
    }
    if (req.method === 'GET' && req.url === '/v1/models') {
      sendJSON(res, 200, {
        object: 'list',
        data: config.models.map((id) => ({ id, object: 'model', owned_by: 'phanthy' })),
      });
      return;
    }
    if (req.method !== 'POST' || req.url !== '/v1/chat/completions') {
      req.resume();
      sendError(res, 404, 'Unknown bridge endpoint.');
      return;
    }
    let body;
    try {
      body = await readBody(req);
    } catch {
      if (!res.destroyed) sendError(res, 400, 'Incomplete request body.');
      return;
    }
    if (!body) {
      sendError(res, 413, 'Request body exceeds 16 MiB.');
      return;
    }
    let model;
    try {
      model = JSON.parse(body).model;
    } catch {
      sendError(res, 400, 'Invalid JSON request.');
      return;
    }
    if (!models.has(model)) {
      sendError(res, 404, 'Model is unavailable in the PCL Chat Completions catalog.');
      return;
    }
    if (res.destroyed) return;
    const upstream = request(new URL(req.url, config.upstream), {
      method: 'POST',
      headers: {
        authorization: `Bearer ${config.upstreamKey}`,
        'content-type': 'application/json',
        'content-length': body.length,
        accept: 'application/json, text/event-stream',
        'accept-encoding': 'identity',
      },
    }, (response) => {
      const headers = {};
      for (const name of ['content-type', 'retry-after', 'x-should-retry', 'x-phanthy-cost-points']) {
        if (response.headers[name] !== undefined) headers[name] = response.headers[name];
      }
      res.writeHead(response.statusCode, headers);
      pipeline(response, res, () => {});
    });
    upstream.on('error', () => {
      if (!res.headersSent && !res.destroyed) {
        sendError(res, 502, 'PCL proxy is unavailable.');
      }
    });
    res.once('close', () => {
      if (!res.writableFinished) upstream.destroy();
    });
    upstream.end(body);
  });
  return server.listen(config.port, '127.0.0.1');
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) {
  try {
    const server = startBridge();
    server.once('listening', () => console.log(`Phanthy CPA bridge at http://127.0.0.1:${server.address().port}/v1`));
    server.once('error', (error) => {
      console.error(`Bridge listener failed (${error.code ?? 'unknown'}).`);
      process.exitCode = 1;
    });
    for (const signal of ['SIGINT', 'SIGTERM']) {
      process.once(signal, () => {
        server.close();
        server.closeAllConnections();
      });
    }
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
