'use strict';

// Isolated environment: temp data/upload dirs and non-default secrets for the test run.
const os = require('os');
const path = require('path');
const fs = require('fs');
const crypto = require('crypto');
const { spawnSync } = require('child_process');
const test = require('node:test');
const assert = require('node:assert/strict');

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'labrats-c2-test-'));
const TEST_PASSWORD = 'test-passcode-' + crypto.randomBytes(4).toString('hex');
process.env.NODE_ENV = 'test';
process.env.C2_PASSWORD = TEST_PASSWORD;
process.env.ACCESS_SECRET = 'test-access-secret';
process.env.REFRESH_SECRET = 'test-refresh-secret';
process.env.FRONTEND_URL = '';
process.env.C2_DATA_FILE = path.join(tmpDir, 'devices.json');
process.env.C2_UPLOADS_DIR = path.join(tmpDir, 'uploads');

const { server } = require('../server.js');

let baseUrl;

function sleep(ms) {
  return new Promise(resolve => setTimeout(resolve, ms));
}

function getSetCookies(res) {
  if (typeof res.headers.getSetCookie === 'function') return res.headers.getSetCookie();
  const raw = res.headers.get('set-cookie');
  return raw ? raw.split(/,(?=\s*[A-Za-z0-9_]+=)/) : [];
}

function cookieValue(cookies, name) {
  for (const c of cookies) {
    const first = c.split(';')[0].trim();
    const eq = first.indexOf('=');
    if (eq > 0 && first.slice(0, eq) === name) return first.slice(eq + 1);
  }
  return null;
}

function relayAgentToken(pass) {
  return crypto.createHash('sha256').update(String(pass) + '|relay-agent').digest('hex').slice(0, 32);
}

async function loginJson(password) {
  const res = await fetch(baseUrl + '/api/auth/login', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
    body: JSON.stringify({ password })
  });
  return { res, cookies: getSetCookies(res) };
}

let session;

test.before(async () => {
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  baseUrl = 'http://127.0.0.1:' + server.address().port;

  fs.writeFileSync(path.join(tmpDir, 'uploads', 'test-vault.txt'), 'vault-file-body');

  // A real device check-in (unauthenticated ingestion) used by the dashboard/tunnel tests.
  const checkin = await fetch(baseUrl + '/checkin', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ deviceId: 'dev-alpha', brand: 'Acme', model: 'X1', alias: '', os: '15', battery: '88%' })
  });
  assert.equal(checkin.status, 200);

  const { res, cookies } = await loginJson(TEST_PASSWORD);
  assert.equal(res.status, 200);
  session = {
    access: cookieValue(cookies, 'access_token'),
    refresh: cookieValue(cookies, 'refresh_token'),
    agentToken: cookieValue(cookies, 'c2_auth_token')
  };
  assert.ok(session.access, 'login must issue an access_token cookie');
  assert.ok(session.refresh, 'login must issue a refresh_token cookie');
});

test.after(async () => {
  await new Promise(resolve => {
    server.close(resolve);
    if (typeof server.closeAllConnections === 'function') server.closeAllConnections();
  });
  try { fs.rmSync(tmpDir, { recursive: true, force: true }); } catch (e) {}
});

test('unauthenticated dashboard requests are rejected', async () => {
  const browser = await fetch(baseUrl + '/', { headers: { Accept: 'text/html' }, redirect: 'manual' });
  assert.equal(browser.status, 302);
  assert.equal(browser.headers.get('location'), '/login');

  const api = await fetch(baseUrl + '/', { redirect: 'manual' });
  assert.equal(api.status, 401);
  const body = await api.json();
  assert.equal(body.error, 'Unauthorized');
});

test('login page and health probe stay public', async () => {
  const loginPage = await fetch(baseUrl + '/login', { headers: { Accept: 'text/html' } });
  assert.equal(loginPage.status, 200);
  const html = await loginPage.text();
  assert.match(html, /C2 OPERATOR AUTH/);
  const csp = loginPage.headers.get('content-security-policy') || '';
  assert.match(csp, /default-src 'self'/);
  assert.match(csp, /script-src 'self' 'unsafe-inline'/);

  const health = await fetch(baseUrl + '/healthz');
  assert.equal(health.status, 200);
  const healthBody = await health.json();
  assert.equal(healthBody.status, 'ok');
});

test('login rejects a wrong passcode and issues no session cookies', async () => {
  const { res, cookies } = await loginJson('definitely-not-the-passcode');
  assert.equal(res.status, 401);
  assert.equal(cookies.length, 0);
});

test('login issues JWT cookies and a passcode-derived relay token (not AUTH_OK_1337)', () => {
  assert.equal(session.agentToken, relayAgentToken(TEST_PASSWORD));
  assert.notEqual(session.agentToken, 'AUTH_OK_1337');
});

test('authenticated dashboard renders targets and vault', async () => {
  const res = await fetch(baseUrl + '/', {
    headers: { Accept: 'text/html', Cookie: 'access_token=' + session.access }
  });
  assert.equal(res.status, 200);
  const html = await res.text();
  assert.match(html, /CONNECTED_TARGETS/);
  assert.match(html, /dev-alpha/);
});

test('legacy universal AUTH_OK_1337 cookie no longer authenticates the operator', async () => {
  const browser = await fetch(baseUrl + '/', {
    headers: { Accept: 'text/html', Cookie: 'c2_auth_token=AUTH_OK_1337' },
    redirect: 'manual'
  });
  assert.equal(browser.status, 302);
  assert.equal(browser.headers.get('location'), '/login');

  const api = await fetch(baseUrl + '/api/rename-device', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Cookie: 'c2_auth_token=AUTH_OK_1337' },
    body: JSON.stringify({ deviceId: 'dev-alpha', alias: 'x' })
  });
  assert.equal(api.status, 401);
});

test('operator routes require a session', async () => {
  const checks = [
    fetch(baseUrl + '/terminal/targets'),
    fetch(baseUrl + '/proxy/terminal/targets'),
    fetch(baseUrl + '/proxy/terminal/exec?cmd=id&deviceId=dev-alpha'),
    fetch(baseUrl + '/c2/downloads/anything.txt'),
    fetch(baseUrl + '/api/profile'),
    fetch(baseUrl + '/api/rename-device', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ deviceId: 'dev-alpha', alias: 'x' })
    }),
    fetch(baseUrl + '/api/delete-exfil', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id: 'nope' })
    }),
    fetch(baseUrl + '/api/auth/rotate', { method: 'POST' })
  ];
  const results = await Promise.all(checks);
  for (const res of results) {
    assert.equal(res.status, 401, res.url + ' must answer 401 without a session');
  }
});

test('authenticated operator APIs work', async () => {
  const cookie = 'access_token=' + session.access;

  const rename = await fetch(baseUrl + '/api/rename-device', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Cookie: cookie },
    body: JSON.stringify({ deviceId: 'dev-alpha', alias: 'Alpha One' })
  });
  assert.equal(rename.status, 200);
  assert.equal((await rename.json()).alias, 'Alpha One');

  const targets = await fetch(baseUrl + '/terminal/targets?deviceId=dev-alpha', { headers: { Cookie: cookie } });
  assert.equal(targets.status, 200);
  const targetsJson = await targets.json();
  assert.equal(targetsJson.targets[0].deviceId, 'Alpha One');

  // Vault downloads require the operator session (see the 401 checks in the previous test).
  const download = await fetch(baseUrl + '/c2/downloads/test-vault.txt', { headers: { Cookie: cookie } });
  assert.equal(download.status, 200);
  assert.equal(await download.text(), 'vault-file-body');
});

test('refresh rotation works and a replayed refresh token revoke the family', async () => {
  const first = await fetch(baseUrl + '/api/auth/rotate', {
    method: 'POST',
    headers: { Cookie: 'refresh_token=' + session.refresh }
  });
  assert.equal(first.status, 200);
  const rotated = cookieValue(getSetCookies(first), 'refresh_token');
  assert.ok(rotated && rotated !== session.refresh);

  // Reusing the original refresh token must be rejected (BREACH detection).
  const replay = await fetch(baseUrl + '/api/auth/rotate', {
    method: 'POST',
    headers: { Cookie: 'refresh_token=' + session.refresh }
  });
  assert.equal(replay.status, 403);
});

test('device check-in by GET query stays public', async () => {
  const res = await fetch(baseUrl + '/?ip=10.0.0.5&device=dev-get&model=G1', { headers: { Accept: '*/*' }, redirect: 'manual' });
  assert.equal(res.status, 200);
  const json = await res.json();
  assert.equal(json.success, true);
});

test('device-controlled dashboard fields are HTML-escaped (stored XSS)', async () => {
  const hostile = {
    deviceId: "dev-xss-1'\"<b>",
    brand: '<img src=x onerror=alert(1)>',
    model: '"><script>alert(2)</script>',
    os: '<b>bold</b>',
    battery: '<svg onload=alert(3)>'
  };
  const checkin = await fetch(baseUrl + '/checkin', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(hostile)
  });
  assert.equal(checkin.status, 200);

  const res = await fetch(baseUrl + '/', {
    headers: { Accept: 'text/html', Cookie: 'access_token=' + session.access }
  });
  assert.equal(res.status, 200);
  const html = await res.text();
  assert.ok(html.includes('&lt;img src=x onerror=alert(1)&gt;'), 'brand must be escaped');
  assert.ok(!html.includes('<img src=x'), 'raw brand markup must not reach the page');
  assert.ok(!html.includes('<script>alert(2)</script>'), 'raw model markup must not reach the page');
  assert.ok(html.includes('&lt;b&gt;bold&lt;/b&gt;'), 'os must be escaped');
  assert.ok(html.includes('&lt;svg onload=alert(3)&gt;'), 'battery must be escaped');
  assert.ok(!html.includes(hostile.deviceId), 'deviceId used inside inline handlers must be escaped');
});

test('vault file names are escaped and uploads stay public', async () => {
  const form = new FormData();
  form.append('file', new Blob(['hello vault']), 'report<img src=x>.txt');
  const upload = await fetch(baseUrl + '/upload', {
    method: 'POST',
    headers: { 'x-device-id': 'dev-alpha' },
    body: form
  });
  assert.equal(upload.status, 200);
  const uploadJson = await upload.json();
  assert.equal(uploadJson.success, true);

  const res = await fetch(baseUrl + '/', {
    headers: { Accept: 'text/html', Cookie: 'access_token=' + session.access }
  });
  const html = await res.text();
  assert.ok(html.includes('report&lt;img src=x&gt;.txt'), 'vault originalName must be escaped');
  assert.ok(!html.includes('>report<img src=x>.txt<'), 'raw vault file name must not reach the page');
});

test('relay tunnel round-trip keeps routing cookies away from agents and merges Set-Cookie', async () => {
  const pollPromise = fetch(baseUrl + '/tunnel-poll?deviceId=dev-alpha');
  await sleep(150);

  const proxyPromise = fetch(baseUrl + '/proxy/terminal/ping?deviceId=dev-alpha', {
    headers: { Cookie: 'access_token=' + session.access }
  });

  const pollRes = await pollPromise;
  const cmd = await pollRes.json();
  assert.equal(cmd.type, 'request');
  assert.ok(cmd.path.startsWith('/terminal/ping'));
  assert.ok(!/[\s;]labrats_route=/.test(' ' + (cmd.cookie || '')), 'relay routing cookie must not be forwarded');
  assert.ok(!/[\s;]access_token=/.test(' ' + (cmd.cookie || '')), 'relay access JWT must not be forwarded');

  const tunnelResponse = await fetch(baseUrl + '/tunnel-response', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      id: cmd.id,
      status: 200,
      contentType: 'text/plain',
      payload: Buffer.from('pong-from-agent').toString('base64'),
      setCookie: 'c2_session=abc123; Path=/; HttpOnly',
      headers: { 'Set-Cookie': 'c2_session=abc123; Path=/; HttpOnly' }
    })
  });
  assert.equal(tunnelResponse.status, 200);

  const proxyRes = await proxyPromise;
  assert.equal(proxyRes.status, 200);
  assert.equal(await proxyRes.text(), 'pong-from-agent');
  const setCookies = getSetCookies(proxyRes);
  assert.ok(setCookies.some(c => c.startsWith('labrats_route=dev-alpha')), 'relay routing cookie must be set');
  assert.ok(setCookies.some(c => c.startsWith('c2_session=abc123')), 'agent session cookie must be passed through');
});

test('CORS is pinned to same-host origins when FRONTEND_URL is unset', async () => {
  const foreign = await fetch(baseUrl + '/healthz', { headers: { Origin: 'https://evil.example' } });
  assert.equal(foreign.headers.get('access-control-allow-origin'), null);

  const preflight = await fetch(baseUrl + '/api/rename-device', {
    method: 'OPTIONS',
    headers: { Origin: 'https://evil.example', 'Access-Control-Request-Method': 'POST' }
  });
  assert.equal(preflight.headers.get('access-control-allow-origin'), null);

  const sameHost = await fetch(baseUrl + '/healthz', { headers: { Origin: baseUrl } });
  assert.equal(sameHost.headers.get('access-control-allow-origin'), baseUrl);
  assert.equal(sameHost.headers.get('access-control-allow-credentials'), 'true');
});

test('production boot fails closed when default secrets are used', () => {
  const baseEnv = { ...process.env };
  delete baseEnv.C2_DATA_FILE;
  delete baseEnv.C2_UPLOADS_DIR;
  delete baseEnv.FRONTEND_URL;
  const env = {
    ...baseEnv,
    NODE_ENV: 'production',
    ACCESS_SECRET: '',
    REFRESH_SECRET: '',
    C2_PASSWORD: ''
  };
  const failed = spawnSync(process.execPath, ['-e', "require('./middleware/auth.js')"], {
    cwd: path.join(__dirname, '..'),
    env,
    encoding: 'utf8'
  });
  assert.equal(failed.status, 1);
  assert.match(failed.stderr, /CRITICAL SECURITY ERROR/);
  assert.match(failed.stderr, /ACCESS_SECRET/);
  assert.match(failed.stderr, /REFRESH_SECRET/);
  assert.match(failed.stderr, /C2_PASSWORD/);

  const ok = spawnSync(process.execPath, ['-e', "require('./middleware/auth.js')"], {
    cwd: path.join(__dirname, '..'),
    env: {
      ...env,
      ACCESS_SECRET: 'a'.repeat(64),
      REFRESH_SECRET: 'b'.repeat(64),
      C2_PASSWORD: 'a-strong-production-passcode'
    },
    encoding: 'utf8'
  });
  assert.equal(ok.status, 0, ok.stderr);
});
