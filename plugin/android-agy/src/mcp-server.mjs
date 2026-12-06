import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import readline from 'node:readline';
import { spawn } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const CONFIG_PATH = path.join(__dirname, '..', 'config.json');
const PAIR_PORT = 8788;
const BRIDGE_BASE = `http://127.0.0.1:${PAIR_PORT}`;

function readJsonSafe(filePath) {
  try {
    if (!fs.existsSync(filePath)) return null;
    return JSON.parse(fs.readFileSync(filePath, 'utf8').replace(/^\uFEFF/, ''));
  } catch {
    return null;
  }
}

function resolveProjectRoot() {
  const cfg = readJsonSafe(CONFIG_PATH);
  if (cfg?.projectRoot && fs.existsSync(cfg.projectRoot)) return cfg.projectRoot;
  if (process.env.ANDROIDAGY_ROOT && fs.existsSync(process.env.ANDROIDAGY_ROOT)) return process.env.ANDROIDAGY_ROOT;
  const repoRelative = path.resolve(__dirname, '..', '..', '..');
  if (fs.existsSync(path.join(repoRelative, 'bin', 'agy-bridge.exe'))) return repoRelative;
  return process.cwd();
}

function getConfigFilePath() {
  return path.join(resolveProjectRoot(), '.androidagy', 'vps.json');
}

function getConfigFingerprint() {
  const cfgFile = getConfigFilePath();
  try {
    if (!fs.existsSync(cfgFile)) return 'none';
    const stat = fs.statSync(cfgFile);
    return `${stat.mtimeMs}:${stat.size}`;
  } catch {
    return 'none';
  }
}

function normalizeRelayWs(raw) {
  const value = String(raw || '').trim();
  if (!value) return '';
  if (/^wss?:\/\//i.test(value)) {
    const u = new URL(value);
    if (!u.pathname || u.pathname === '/') u.pathname = '/ws/host';
    return u.toString();
  }
  if (/^https?:\/\//i.test(value)) {
    const u = new URL(value);
    u.protocol = u.protocol === 'https:' ? 'wss:' : 'ws:';
    if (!u.pathname || u.pathname === '/') u.pathname = '/ws/host';
    return u.toString();
  }
  return value;
}

function buildBridgeSpec() {
  const root = resolveProjectRoot();
  const bridgeExe = path.join(root, 'bin', 'agy-bridge.exe');
  const vps = readJsonSafe(getConfigFilePath());
  const stateDir = path.join(root, '.androidagy', 'bridge');
  const workspaces = Array.isArray(vps?.workspace) && vps.workspace.length > 0 ? vps.workspace : [root];

  const args = ['--pair-port', String(PAIR_PORT), '--state-dir', stateDir];
  const env = { ...process.env };
  for (const key of Object.keys(env)) {
    if (key.startsWith('ANTIGRAVITY_')) delete env[key];
  }
  const explicitMode = vps?.mode === 'direct' || vps?.mode === 'relay' ? vps.mode : null;
  const useRelay = explicitMode ? explicitMode === 'relay' && Boolean(vps?.relayWs) : Boolean(vps?.relayWs);

  if (useRelay) {
    const relayWs = normalizeRelayWs(vps.relayWs);
    args.push('--mode', 'relay', '--relay', relayWs);
    if (vps.tlsPin) args.push(`--relay-tls-pin=${String(vps.tlsPin).trim()}`);
    if (vps.enrollmentKey) env.AGY_RELAY_ENROLLMENT_KEY = String(vps.enrollmentKey).trim();
  } else {
    args.push('--mode', 'direct');
  }
  for (const ws of workspaces) {
    if (typeof ws === 'string' && fs.existsSync(ws)) args.push('--workspace', ws);
  }
  return { root, bridgeExe, args, env, fingerprint: getConfigFingerprint() };
}

function localRequest(method, urlPath) {
  return new Promise((resolve, reject) => {
    const req = http.request(
      {
        hostname: '127.0.0.1',
        port: PAIR_PORT,
        path: urlPath,
        method,
        timeout: 4000,
        headers: { Host: `127.0.0.1:${PAIR_PORT}`, Origin: BRIDGE_BASE },
      },
      (res) => {
        let body = '';
        res.setEncoding('utf8');
        res.on('data', (chunk) => { body += chunk; });
        res.on('end', () => {
          try {
            resolve({ status: res.statusCode || 0, json: JSON.parse(body) });
          } catch {
            resolve({ status: res.statusCode || 0, json: null, text: body });
          }
        });
      }
    );
    req.on('error', reject);
    req.on('timeout', () => req.destroy(new Error('timeout')));
    req.end();
  });
}

let bridgeChild = null;
let bridgeFingerprint = null;
let restartTimer = null;
let shuttingDown = false;

async function isBridgeAlive() {
  try {
    const res = await localRequest('GET', '/api/status');
    return res.status === 200 && res.json != null;
  } catch {
    return false;
  }
}

async function stopBridgeChild() {
  const child = bridgeChild;
  bridgeChild = null;
  bridgeFingerprint = null;
  if (!child) return;
  try { child.kill('SIGTERM'); } catch {}
  await new Promise((r) => setTimeout(r, 400));
  try { if (!child.killed) child.kill('SIGKILL'); } catch {}
}

async function ensureBridgeRunning() {
  if (shuttingDown || bridgeChild) return;
  if (await isBridgeAlive()) return;

  const spec = buildBridgeSpec();
  if (!fs.existsSync(spec.bridgeExe)) return;

  const child = spawn(spec.bridgeExe, spec.args, {
    cwd: spec.root,
    env: spec.env,
    windowsHide: true,
    stdio: ['ignore', 'ignore', 'ignore'],
  });
  bridgeChild = child;
  bridgeFingerprint = spec.fingerprint;

  child.on('exit', () => {
    if (bridgeChild === child) {
      bridgeChild = null;
      bridgeFingerprint = null;
    }
    if (!shuttingDown) {
      clearTimeout(restartTimer);
      restartTimer = setTimeout(() => { ensureBridgeRunning().catch(() => {}); }, 2000);
    }
  });
  child.on('error', () => {
    if (bridgeChild === child) {
      bridgeChild = null;
      bridgeFingerprint = null;
    }
  });
}

// Auto-reload bridge when user updates .androidagy/vps.json from the AGY sidebar panel.
const configWatchTimer = setInterval(() => {
  if (shuttingDown || !bridgeChild) return;
  const current = getConfigFingerprint();
  if (bridgeFingerprint !== null && current !== bridgeFingerprint) {
    stopBridgeChild().then(() => ensureBridgeRunning()).catch(() => {});
  }
}, 1500);
configWatchTimer.unref?.();

function cleanup() {
  shuttingDown = true;
  clearInterval(configWatchTimer);
  clearTimeout(restartTimer);
  try { bridgeChild?.kill(); } catch {}
}

process.on('SIGINT', () => { cleanup(); process.exit(0); });
process.on('SIGTERM', () => { cleanup(); process.exit(0); });
process.on('exit', cleanup);

// Auto-launch AndroidAgy PC Bridge immediately when Antigravity loads this plugin MCP server.
ensureBridgeRunning().catch(() => {});

// Lightweight JSON-RPC 2.0 MCP stdio server (zero external dependencies)
const TOOLS = [
  {
    name: 'phone_status',
    description: 'Get AndroidAgy PC Bridge connection status, TLS 1.3 pin status, and active pairing code.',
    inputSchema: { type: 'object', properties: {}, additionalProperties: false },
  },
  {
    name: 'phone_rotate_pair',
    description: 'Rotate and return a fresh 6-digit AndroidAgy pairing code and QR status.',
    inputSchema: { type: 'object', properties: {}, additionalProperties: false },
  },
];

function send(msg) {
  process.stdout.write(JSON.stringify(msg) + '\n');
}

async function handleRequest(req) {
  const { id, method, params } = req;
  if (method === 'initialize') {
    return send({
      jsonrpc: '2.0',
      id,
      result: {
        protocolVersion: params?.protocolVersion || '2024-11-05',
        capabilities: { tools: {} },
        serverInfo: { name: 'android-agy', version: '1.0.0' },
      },
    });
  }
  if (method === 'notifications/initialized' || method === 'initialized') return;
  if (method === 'ping') {
    return send({ jsonrpc: '2.0', id, result: {} });
  }
  if (method === 'tools/list') {
    return send({ jsonrpc: '2.0', id, result: { tools: TOOLS } });
  }
  if (method === 'tools/call') {
    const name = params?.name;
    try {
      await ensureBridgeRunning();
      if (name === 'phone_status') {
        const res = await localRequest('GET', '/api/status');
        const payload = res.json ? { ...res.json, qrSvgDataUrl: undefined } : { ok: false, status: res.status };
        return send({
          jsonrpc: '2.0',
          id,
          result: { content: [{ type: 'text', text: JSON.stringify(payload, null, 2) }] },
        });
      }
      if (name === 'phone_rotate_pair') {
        const res = await localRequest('POST', '/api/pair/rotate');
        const payload = res.json ? { ...res.json, qrSvgDataUrl: undefined } : { ok: false, status: res.status };
        return send({
          jsonrpc: '2.0',
          id,
          result: { content: [{ type: 'text', text: JSON.stringify(payload, null, 2) }] },
        });
      }
      return send({
        jsonrpc: '2.0',
        id,
        error: { code: -32601, message: `Unknown tool: ${name}` },
      });
    } catch (err) {
      return send({
        jsonrpc: '2.0',
        id,
        result: { isError: true, content: [{ type: 'text', text: String(err?.message || err) }] },
      });
    }
  }
  if (id !== undefined) {
    send({ jsonrpc: '2.0', id, error: { code: -32601, message: `Method not found: ${method}` } });
  }
}

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on('line', (line) => {
  const trimmed = line.trim();
  if (!trimmed) return;
  try {
    const parsed = JSON.parse(trimmed);
    handleRequest(parsed).catch(() => {});
  } catch {}
});
rl.on('close', () => {
  cleanup();
  process.exit(0);
});
