const { spawn } = require("node:child_process");
const readline = require("node:readline");
const fs = require("node:fs");
const path = require("node:path");
const assert = require("node:assert/strict");

const workspace = path.resolve(__dirname, "../../../..");
const work = path.join(workspace, ".work");
fs.mkdirSync(work, { recursive: true });
const root = fs.mkdtempSync(path.join(work, "acp-probe-"));
const local = path.join(root, "local");
const roaming = path.join(root, "roaming");
const temp = path.join(root, "temp");
for (const item of [local, roaming, temp]) fs.mkdirSync(item);
const executable = process.env.ANDROIDAGY_LIVE_AGY || (process.platform === "win32"
  ? path.join(process.env.LOCALAPPDATA, "agy", "bin", "agy.exe")
  : "agy");
const env = {
  ...process.env, HOME: root, USERPROFILE: root, APPDATA: roaming, LOCALAPPDATA: local,
  TEMP: temp, TMP: temp, TMPDIR: temp, XDG_CONFIG_HOME: path.join(root, "config"),
  XDG_CACHE_HOME: path.join(root, "cache"), XDG_DATA_HOME: path.join(root, "data"),
};
const acp = spawn(executable, ["acp", "--stdio", "--disable-telemetry", "--log-file", path.join(root, "acp.log")], {
  cwd: root,
  env,
  stdio: ["pipe", "pipe", "inherit"],
  windowsHide: true,
});
let next = 0;
const pending = new Map();
let gotPermission = false;
const updates = new Set();

function send(message) {
  const frame = { jsonrpc: "2.0", ...message };
  console.log("SEND", JSON.stringify(frame));
  acp.stdin.write(JSON.stringify(frame) + "\n");
}

function request(method, params) {
  const id = ++next;
  const response = new Promise((resolve, reject) => {
    const timeout = setTimeout(() => reject(new Error(method + " timed out")), 45000);
    pending.set(id, (message) => {
      clearTimeout(timeout);
      pending.delete(id);
      if (message.error) {
        reject(Object.assign(new Error(message.error.message), { code: message.error.code }));
      } else {
        resolve(message.result);
      }
    });
  });
  send({ id, method, params });
  return response;
}

readline.createInterface({ input: acp.stdout }).on("line", (line) => {
  let frame;
  try { frame = JSON.parse(line); } catch { return; }
  if (frame.params?.update?.sessionUpdate !== "available_commands_update") console.log("RECV", line);
  if (frame.method === "session/request_permission") {
    gotPermission = true;
    const option = frame.params.options.find((opt) => opt.kind === "reject_once");
    const outcome = option ? { outcome: "selected", optionId: option.optionId } : { outcome: "cancelled" };
    send({ id: frame.id, result: { outcome } });
  } else if (frame.method === "session/update") {
    updates.add(frame.params.update.sessionUpdate);
  } else if (frame.method && frame.id !== undefined) {
    send({ id: frame.id, error: { code: -32601, message: "Client method unsupported during probe" } });
  } else if (frame.id !== undefined) {
    pending.get(frame.id)?.(frame);
  }
});

async function main() {
  const initialized = await request("initialize", { protocolVersion: 1, clientInfo: { name: "androidagy-probe", version: "0.1" }, clientCapabilities: {} });
  assert.equal(initialized.protocolVersion, 1);
  console.log("LIVE_PROMPT_CAPABILITIES", JSON.stringify(initialized.agentCapabilities?.promptCapabilities ?? {}));
  if (process.argv.includes("--capabilities")) return;
  const scope = { cwd: root, mcpServers: [] };
  const session = await request("session/new", scope);
  const sessionId = session.sessionId;
  assert.ok(sessionId);
  const config = session.configOptions ?? [];
  if (process.argv.includes("--usage")) {
    const model = config.find((option) => option.id === "model");
    const changed = model?.options.find((option) => option.value !== model.currentValue && option.value.startsWith("gemini"));
    assert.ok(changed, "session/new must advertise an alternate Gemini model");
    const updated = await request("session/set_config_option", { sessionId, configId: model.id, value: changed.value });
    const effort = updated.configOptions.find((option) => option.id === "thought_level");
    const level = effort?.options.find((option) => option.value !== effort.currentValue);
    assert.ok(level, "model must advertise an alternate reasoning effort");
    const configured = await request("session/set_config_option", { sessionId, configId: effort.id, value: level.value });
    console.log("LIVE_CONFIG_SWITCH", configured.configOptions.filter((option) => [model.id, effort.id].includes(option.id)));
    const response = await request("session/prompt", { sessionId, prompt: [{ type: "text", text: "Reply with the single word ready. Do not use tools or modify files." }] });
    assert.equal(response.stopReason, "end_turn");
    assert.ok(response.usage, "session/prompt returned usage");
    console.log("LIVE_USAGE", JSON.stringify(response.usage));
    const loaded = await request("session/load", { sessionId, ...scope });
    console.log("LIVE_LOAD_CONFIG", loaded.configOptions?.filter((option) => [model.id, effort.id].includes(option.id)));
    await request("session/close", { sessionId });
    return;
  }
  for (const setting of config) {
    const candidate = setting.options?.find((option) => option.value === setting.currentValue);
    if (candidate) {
      await request("session/set_config_option", { sessionId, configId: setting.id, value: setting.currentValue });
    }
  }
  if (process.argv.includes("--attachments")) {
    assert.equal(initialized.agentCapabilities?.promptCapabilities?.image, true);
    const image = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aKLsAAAAASUVORK5CYII=";
    const imagePath = path.join(root, "probe.png");
    fs.writeFileSync(imagePath, Buffer.from(image, "base64"));
    const refs = { attachments: [{ id: "probe-image", name: "probe.png", mimeType: "image/png", size: fs.statSync(imagePath).size, kind: "image", localPath: imagePath }] };
    const response = await request("session/prompt", { sessionId, prompt: [
      { type: "image", mimeType: "image/png", data: image },
      { type: "text", text: "Reply exactly with the word received.\n\nAndroidAgy attachments (saved on this PC):\n" + JSON.stringify(refs) },
    ] });
    assert.equal(response.stopReason, "end_turn");
    console.log("LIVE_ATTACHMENT_PROMPT image content, path context, and end_turn");
  } else if (!process.argv.includes("--lifecycle-only")) {
    const prompt = (text) => ({ sessionId, prompt: [{ type: "text", text }] });
    const completed = await request("session/prompt", prompt("Reply with the single word pong. Do not use any tools or modify any files."));
    assert.equal(completed.stopReason, "end_turn");
    const target = path.join(root, "permission-probe.txt");
    await request("session/prompt", prompt("Use the write_to_file tool exactly once to create " + target + " with the text 'AndroidAgy ACP probe'. Do not modify any other files. If the request is rejected, finish the interaction without trying another tool."));
    assert.ok(gotPermission, "agent must request permission for the test file");
    assert.ok(!fs.existsSync(target), "denied edit must leave the test file absent");
    const anotherTurn = request("session/prompt", prompt("Think about the word cancel and then reply with it. Do not use tools."));
    send({ method: "session/cancel", params: { sessionId } });
    assert.equal((await anotherTurn).stopReason, "cancelled");
    console.log("LIVE_PERMISSION", gotPermission, "UPDATES", [...updates].sort().join(","));
  }
  await request("session/load", { sessionId, ...scope });
  await request("session/close", { sessionId });
  try {
    await request("session/delete", { sessionId });
    console.log("LIVE_DELETE supported");
  } catch (error) {
    if (error.code !== -32601) throw error;
    console.log("LIVE_DELETE method_not_found");
  }
}

main().catch((error) => {
  console.error(error.message);
  process.exitCode = 1;
}).finally(() => acp.stdin.end());
