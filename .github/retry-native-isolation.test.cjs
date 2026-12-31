const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');
const test = require('node:test');
const root = path.resolve(__dirname, '..');
const read = name => fs.readFileSync(path.join(root, name), 'utf8').replaceAll('\r\n', '\n');

function jobs(source) {
  const headers = [...source.matchAll(/^  ([a-z][a-z0-9_]*):$/gm)];
  return new Map(headers.map((header, index) => [header[1], source.slice(header.index, headers[index + 1]?.index)]));
}

test('real Codex retry smoke uses a fresh Windows job without replacing full tests', () => {
  const source = read('.github/workflows/windows-restart.yml');
  const blocks = jobs(source);
  const full = blocks.get('windows');
  const native = blocks.get('native_retry');
  assert.ok(full && native, 'both full-suite and dedicated native jobs are mandatory');
  assert.match(full, /name: Full Windows tests/);
  assert.match(full, /name: Windows critical user journeys/);
  assert.match(full, /node \.github\/retry-evidence-regression\.cjs/);
  assert.doesNotMatch(full, /retry-native-smoke/);
  assert.match(native, /runs-on: windows-2025/);
  assert.match(native, /windows-restart-env\.ps1/);
  assert.match(native, /node \.github\/retry-native-smoke\.cjs/);
  assert.doesNotMatch(native, /continue-on-error|CC_WINDOWS_TASK_TESTS/);
  assert.equal((source.match(/node \.github\/retry-native-smoke\.cjs/g) || []).length, 1);
});

test('ordinary CI and release verification enforce the native isolation contract', () => {
  for (const name of ['.github/workflows/ci.yml', '.github/workflows/release-fork.yml']) {
    assert.match(read(name), /node --test \.github\/retry-native-isolation\.test\.cjs/, name);
  }
});

test('cold native compilation has a bounded budget without weakening runtime assertions', () => {
  const source = read('.github/retry-native-smoke.cjs');
  assert.match(source, /'-timeout=3m'/);
  assert.match(source.slice(source.indexOf('const result=spawnSync')), /timeout:300000/);
  assert.match(source, /--- PASS: TestRetryHistoryNativeCodexSteeredSuccessPreservesSupplement/);
});

test('real native history fixture disables unrelated plugin bootstrap and verifies effective flags', () => {
  const source = read('agent/codex/retry_history_native_test.go');
  for (const setting of ['features.plugins=false', 'features.plugin_discovery_prefetch=false', 'features.recommended_plugins=false',
    'features.apps=false', 'plugins._default.enabled=false', 'check_for_update_on_startup=false']) {
    assert.ok(source.includes('"' + setting + '"'), setting);
  }
  assert.match(source, /"config\/read"/);
  assert.match(source, /config\.Config\.Features\[feature\]/);
  assert.match(source, /beforeMaintenance != 5/);
  assert.match(source, /s\.CurrentSessionID\(\) != id/);
  assert.match(source, /networkRequests\.Load\(\) != beforeMaintenance/);
});
