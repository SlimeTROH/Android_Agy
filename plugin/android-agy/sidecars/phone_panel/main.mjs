import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { spawn } from 'node:child_process';
import { fileURLToPath, pathToFileURL } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const INDEX_HTML_PATH = path.join(__dirname, 'index.html');
const CONFIG_PATH = path.join(__dirname, '..', '..', 'config.json');

const PAIR_PORT = 8788;
const BRIDGE_BASE = `http://127.0.0.1:${PAIR_PORT}`;

async function loadSidecarSdk() {
  try {
    return await import('sidecar_sdk');
  } catch {
    const fallback = path.join(
      os.homedir(),
      '.gemini',
      'antigravity',
      'lib',
      'node_modules',
      'sidecar_sdk',
      'index.mjs'
    );
    return await import(pathToFileURL(fallback).href);
  }
}

function readJsonSafe(filePath) {
  try {
    if (!fs.existsSync(filePath)) return null;
    const raw = fs.readFileSync(filePath, 'utf8').replace(/^\uFEFF/, '');
    return JSON.parse(raw);
  } catch {
    return null;
  }
}

function resolveProjectRoot() {
  const cfg = readJsonSafe(CONFIG_PATH);
  if (cfg?.projectRoot && fs.existsSync(cfg.projectRoot)) {
    return cfg.projectRoot;
  }
  const envRoot = process.env.ANDROIDAGY_ROOT;
  if (envRoot && fs.existsSync(envRoot)) {
    return envRoot;
  }
  const repoRelative = path.resolve(__dirname, '..', '..', '..', '..');
  if (fs.existsSync(path.join(repoRelative, 'bin', 'agy-bridge.exe'))) {
    return repoRelative;
  }
  return process.cwd();
}

function normalizeRelayUrls(raw) {
  const trimmed = String(raw || '').trim();
  if (!trimmed) return { publicUrl: '', relayWs: '' };
  let parsed;
  try {
    parsed = new URL(/^[a-z]+:\/\//i.test(trimmed) ? trimmed : `https://${trimmed}`);
  } catch {
    throw new Error('中转地址格式无效，请输入 https:// 或 wss:// 地址');
  }
  const isSecure = parsed.protocol === 'https:' || parsed.protocol === 'wss:';
  const isPlain = parsed.protocol === 'http:' || parsed.protocol === 'ws:';
  if (!isSecure && !isPlain) {
    throw new Error('中转地址仅支持 https://、wss://、http:// 或 ws://');
  }
  const publicUrl = `${isSecure ? 'https:' : 'http:'}//${parsed.host}`;
  const wsPath = parsed.pathname && parsed.pathname !== '/' ? parsed.pathname : '/ws/host';
  const relayWs = `${isSecure ? 'wss:' : 'ws:'}//${parsed.host}${wsPath}`;
  return { publicUrl, relayWs };
}

function readUserConfig() {
  const root = resolveProjectRoot();
  const vpsCfgPath = path.join(root, '.androidagy', 'vps.json');
  const vps = readJsonSafe(vpsCfgPath) || {};
  const explicitMode = vps.mode === 'direct' || vps.mode === 'relay' ? vps.mode : null;
  const mode = explicitMode || (vps.relayWs ? 'relay' : 'direct');
  const workspaces = Array.isArray(vps.workspace) && vps.workspace.length > 0 ? vps.workspace : [root];
  return {
    root,
    vpsCfgPath,
    raw: vps,
    mode,
    publicUrl: String(vps.publicUrl || ''),
    relayWs: String(vps.relayWs || ''),
    tlsPin: String(vps.tlsPin || ''),
    hasEnrollmentKey: Boolean(vps.enrollmentKey),
    enrollmentKey: String(vps.enrollmentKey || ''),
    workspaces,
  };
}

function writeUserConfig(input) {
  const current = readUserConfig();
  const mode = input?.mode === 'relay' ? 'relay' : 'direct';
  const next = { ...current.raw, mode };

  if (mode === 'relay') {
    const rawRelay = String(input?.relayUrl ?? input?.relayWs ?? current.relayWs ?? current.publicUrl ?? '').trim();
    if (!rawRelay) {
      throw new Error('公网中转模式必须填写中转服务器地址');
    }
    const { publicUrl, relayWs } = normalizeRelayUrls(rawRelay);
    next.publicUrl = publicUrl;
    next.relayWs = relayWs;

    const incomingKey = typeof input?.enrollmentKey === 'string' ? input.enrollmentKey.trim() : '';
    if (incomingKey) {
      next.enrollmentKey = incomingKey;
    } else if (!next.enrollmentKey) {
      throw new Error('首次配置公网中转时必须填写主机注册密钥 (Enrollment Key)');
    }

    const incomingPin = typeof input?.tlsPin === 'string' ? input.tlsPin.trim() : '';
    if (incomingPin) {
      if (!/^sha256\/[A-Za-z0-9+/=]{40,}$/.test(incomingPin)) {
        throw new Error('TLS 指纹格式应为 sha256/<Base64>');
      }
      next.tlsPin = incomingPin;
    } else {
      delete next.tlsPin;
    }
  } else {
    // Keep saved relay fields if user wants to switch back later, just mark mode = direct.
    if (typeof input?.relayUrl === 'string' && input.relayUrl.trim()) {
      const { publicUrl, relayWs } = normalizeRelayUrls(input.relayUrl.trim());
      next.publicUrl = publicUrl;
      next.relayWs = relayWs;
    }
    if (typeof input?.tlsPin === 'string') {
      const p = input.tlsPin.trim();
      if (p) next.tlsPin = p;
      else delete next.tlsPin;
    }
    if (typeof input?.enrollmentKey === 'string' && input.enrollmentKey.trim()) {
      next.enrollmentKey = input.enrollmentKey.trim();
    }
  }

  if (Array.isArray(input?.workspaces)) {
    const cleaned = input.workspaces.map((w) => String(w || '').trim()).filter(Boolean);
    next.workspace = cleaned.length > 0 ? cleaned : [current.root];
  } else if (!Array.isArray(next.workspace) || next.workspace.length === 0) {
    next.workspace = [current.root];
  }

  fs.mkdirSync(path.dirname(current.vpsCfgPath), { recursive: true });
  const tmpPath = `${current.vpsCfgPath}.tmp-${process.pid}`;
  fs.writeFileSync(tmpPath, JSON.stringify(next, null, 2) + '\n', { encoding: 'utf8', mode: 0o600 });
  fs.renameSync(tmpPath, current.vpsCfgPath);
  return readUserConfig();
}

function loadBridgeLaunchSpec() {
  const cfg = readUserConfig();
  const bridgeExe = path.join(cfg.root, 'bin', 'agy-bridge.exe');
  const stateDir = path.join(cfg.root, '.androidagy', 'bridge');

  const args = ['--pair-port', String(PAIR_PORT), '--state-dir', stateDir];
  const env = { ...process.env };
  // Strip sidecar-only ANTIGRAVITY_* vars so agy-bridge & agy acp run cleanly outside sidecar context.
  for (const key of Object.keys(env)) {
    if (key.startsWith('ANTIGRAVITY_')) delete env[key];
  }
  const useRelay = cfg.mode === 'relay' && Boolean(cfg.relayWs);

  if (useRelay) {
    args.push('--mode', 'relay', '--relay', cfg.relayWs);
    if (cfg.tlsPin) {
      args.push(`--relay-tls-pin=${cfg.tlsPin}`);
    }
    if (cfg.enrollmentKey) {
      env.AGY_RELAY_ENROLLMENT_KEY = cfg.enrollmentKey;
    }
  } else {
    args.push('--mode', 'direct');
  }

  for (const ws of cfg.workspaces) {
    if (typeof ws === 'string' && fs.existsSync(ws)) {
      args.push('--workspace', ws);
    }
  }

  return {
    root: cfg.root,
    bridgeExe,
    vpsCfgPath: cfg.vpsCfgPath,
    mode: useRelay ? 'relay' : 'direct',
    args,
    env,
    hasVpsConfig: useRelay,
  };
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
        headers: {
          Host: `127.0.0.1:${PAIR_PORT}`,
          Origin: BRIDGE_BASE,
        },
      },
      (res) => {
        let body = '';
        res.setEncoding('utf8');
        res.on('data', (chunk) => {
          body += chunk;
        });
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
    req.on('timeout', () => {
      req.destroy(new Error('timeout'));
    });
    req.end();
  });
}

const supervisor = {
  child: null,
  pid: null,
  paused: false,
  external: false,
  lastError: null,
  startedAt: null,
  restartTimer: null,
  restarting: false,
  logs: [],
};

function pushLog(line) {
  const clean = String(line || '').trim();
  if (!clean) return;
  if (/^[#\s]{10,}$/.test(clean)) return;
  const ts = new Date().toLocaleTimeString('zh-CN', { hour12: false });
  supervisor.logs.push(`[${ts}] ${clean}`);
  if (supervisor.logs.length > 40) {
    supervisor.logs.splice(0, supervisor.logs.length - 40);
  }
}

async function isBridgeAlive() {
  try {
    const res = await localRequest('GET', '/api/status');
    return res.status === 200 && res.json != null;
  } catch {
    return false;
  }
}

async function startBridge() {
  if (supervisor.paused || supervisor.child) return;
  if (await isBridgeAlive()) {
    supervisor.external = true;
    supervisor.lastError = null;
    pushLog('检测到本机已有运行中的 AndroidAgy Bridge，直接复用。');
    return;
  }

  const spec = loadBridgeLaunchSpec();
  if (!fs.existsSync(spec.bridgeExe)) {
    supervisor.lastError = `找不到 ${spec.bridgeExe}，请先运行 scripts/build-backend.ps1`;
    pushLog(supervisor.lastError);
    return;
  }

  supervisor.external = false;
  supervisor.lastError = null;
  supervisor.startedAt = new Date().toISOString();
  pushLog(`正在启动 PC Bridge（${spec.mode === 'relay' ? '公网加密中转' : '局域网直连'}）...`);

  const child = spawn(spec.bridgeExe, spec.args, {
    cwd: spec.root,
    env: spec.env,
    windowsHide: true,
    stdio: ['ignore', 'pipe', 'pipe'],
  });

  supervisor.child = child;
  supervisor.pid = child.pid || null;

  const consume = (chunk) => {
    const lines = String(chunk).split(/\r?\n/);
    for (const line of lines) pushLog(line);
  };
  child.stdout?.on('data', consume);
  child.stderr?.on('data', consume);

  child.on('error', (err) => {
    supervisor.lastError = `启动失败: ${err.message}`;
    pushLog(supervisor.lastError);
  });

  child.on('exit', (code, signal) => {
    if (supervisor.child === child) {
      supervisor.child = null;
      supervisor.pid = null;
    }
    pushLog(`Bridge 进程退出 (code=${code}, signal=${signal || 'none'})`);
    if (!supervisor.paused && !supervisor.restarting) {
      clearTimeout(supervisor.restartTimer);
      supervisor.restartTimer = setTimeout(() => {
        startBridge().catch(() => {});
      }, 2500);
    }
  });
}

async function stopBridge() {
  clearTimeout(supervisor.restartTimer);
  const child = supervisor.child;
  if (!child) return;
  supervisor.child = null;
  supervisor.pid = null;
  try {
    child.kill('SIGTERM');
  } catch {}
  await new Promise((r) => setTimeout(r, 400));
  try {
    if (!child.killed) child.kill('SIGKILL');
  } catch {}
}

async function restartBridge() {
  supervisor.restarting = true;
  supervisor.paused = false;
  try {
    await stopBridge();
    await startBridge();
  } finally {
    supervisor.restarting = false;
  }
}

process.on('SIGINT', () => {
  stopBridge().finally(() => process.exit(0));
});
process.on('SIGTERM', () => {
  stopBridge().finally(() => process.exit(0));
});
process.on('exit', () => {
  try {
    supervisor.child?.kill();
  } catch {}
});

const { SidecarApp, Response } = await loadSidecarSdk();
const app = new SidecarApp();

app.page('/', () => new Response(fs.readFileSync(INDEX_HTML_PATH, 'utf8'), {
  contentType: 'text/html; charset=utf-8',
  headers: { 'Cache-Control': 'no-store, no-cache, must-revalidate' },
}));

app.api(
  '/api/state',
  async () => {
    let bridge = null;
    let reachable = false;
    try {
      const res = await localRequest('GET', '/api/status');
      if (res.status === 200 && res.json) {
        bridge = res.json;
        reachable = true;
      }
    } catch {
      reachable = false;
    }
    if (!reachable && !supervisor.paused && !supervisor.child) {
      startBridge().catch(() => {});
    }
    const cfg = readUserConfig();
    return {
      ok: true,
      reachable,
      paused: supervisor.paused,
      external: supervisor.external,
      pid: supervisor.pid,
      startedAt: supervisor.startedAt,
      lastError: supervisor.lastError,
      bridge,
      config: {
        mode: cfg.mode,
        publicUrl: cfg.publicUrl,
        relayWs: cfg.relayWs,
        tlsPin: cfg.tlsPin,
        hasEnrollmentKey: cfg.hasEnrollmentKey,
        workspaces: cfg.workspaces,
      },
      logs: supervisor.logs.slice(-20),
    };
  },
  'GET'
);

app.api(
  '/api/config',
  async (data) => {
    try {
      const updated = writeUserConfig(data || {});
      pushLog(`已保存连接配置（${updated.mode === 'relay' ? '公网加密中转' : '局域网直连'}），正在重新连接...`);
      if (supervisor.child) {
        await restartBridge();
      } else {
        // MCP server watches .androidagy/vps.json and reloads automatically; if not running, start directly.
        setTimeout(() => {
          isBridgeAlive().then((alive) => {
            if (!alive && !supervisor.paused) startBridge().catch(() => {});
          });
        }, 1200);
      }
      return {
        ok: true,
        config: {
          mode: updated.mode,
          publicUrl: updated.publicUrl,
          relayWs: updated.relayWs,
          tlsPin: updated.tlsPin,
          hasEnrollmentKey: updated.hasEnrollmentKey,
          workspaces: updated.workspaces,
        },
      };
    } catch (err) {
      return { ok: false, error: err?.message || String(err) };
    }
  },
  'POST'
);

app.api(
  '/api/rotate',
  async () => {
    try {
      const res = await localRequest('POST', '/api/pair/rotate');
      if (res.status === 200 && res.json) {
        return { ok: true, bridge: res.json };
      }
      return { ok: false, error: res.text || `HTTP ${res.status}` };
    } catch (err) {
      return { ok: false, error: err.message };
    }
  },
  'POST'
);

app.api(
  '/api/restart',
  async () => {
    await restartBridge();
    return { ok: true };
  },
  'POST'
);

app.api(
  '/api/toggle',
  async (data) => {
    const pause = Boolean(data?.pause);
    supervisor.paused = pause;
    if (pause) {
      await stopBridge();
      pushLog('用户手动暂停了手机远程连接。');
    } else {
      await startBridge();
    }
    return { ok: true, paused: supervisor.paused };
  },
  'POST'
);

// Auto-start PC Bridge immediately when Antigravity boots this sidecar.
startBridge().catch((err) => {
  supervisor.lastError = err.message;
  pushLog(`自动启动异常: ${err.message}`);
});

await app.run();
