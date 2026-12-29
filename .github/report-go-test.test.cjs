const test = require('node:test');
const assert = require('node:assert/strict');
const { collectFailures, annotation, renderReport } = require('./report-go-test.cjs');

function log(...events) {
  return events.map(event => typeof event === 'string' ? event : JSON.stringify(event)).join('\n');
}

test('reports a failed test with its assertion and omits the package duplicate', () => {
  const failures = collectFailures(log(
    { Action: 'output', Package: 'example/core', Test: 'TestWake', Output: 'relay_ps_wake_test.go:42: wrong native session\n' },
    { Action: 'fail', Package: 'example/core', Test: 'TestWake' },
    { Action: 'fail', Package: 'example/core' },
  ));
  assert.equal(failures.length, 1);
  assert.equal(failures[0].name, 'example/core / TestWake');
  assert.match(failures[0].output, /wrong native session/);
});

test('does not mistake passing test output for a failure', () => {
  const text = log(
    { Action: 'output', Package: 'example/core', Test: 'TestFixture', Output: '--- FAIL: deliberately quoted fixture\n' },
    { Action: 'pass', Package: 'example/core', Test: 'TestFixture' },
    { Action: 'skip', Package: 'example/optional', Test: 'TestOptional' },
    { Action: 'pass', Package: 'example/core' },
  );
  assert.deepEqual(renderReport(text, 'success'), []);
});

test('retains compiler diagnostics for a package-level failure', () => {
  const failures = collectFailures(log(
    'core/example.go:7: undefined symbol',
    { Action: 'fail', Package: 'example/core' },
  ));
  assert.equal(failures.length, 1);
  assert.match(failures[0].output, /undefined symbol/);
});

test('escapes workflow command data instead of injecting another command', () => {
  const value = annotation({ name: 'pkg%\n::warning::not-a-command', output: 'detail\r\nnext' });
  assert.match(value, /pkg%25%0A::warning::not-a-command/);
  assert.match(value, /detail%0D%0Anext/);
  assert.equal(value.split('\n').length, 1);
});

test('bounds long output while keeping the latest assertion', () => {
  const events = Array.from({ length: 100 }, (_, index) => ({ Action: 'output', Package: 'example/core', Test: 'TestWake', Output: 'line-' + index + '\n' }));
  events.push({ Action: 'fail', Package: 'example/core', Test: 'TestWake' });
  const [failure] = collectFailures(log(...events));
  assert.doesNotMatch(failure.output, /line-0\n/);
  assert.match(failure.output, /line-99/);
  assert.ok(failure.output.length <= 6000);
});

test('reports command failures even when no Go JSON failure exists', () => {
  const report = renderReport('go: build failed before test execution', 'failure');
  assert.equal(report.length, 1);
  assert.match(report[0], /build failed before test execution/);
});
