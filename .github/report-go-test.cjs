const fs = require('node:fs');
const path = require('node:path');

function appendTail(tails, key, output) {
  const tail = tails.get(key) || [];
  tail.push(String(output).slice(-2048));
  if (tail.length > 20) tail.shift();
  tails.set(key, tail);
}

function collectFailures(text) {
  const tails = new Map();
  const raw = [];
  const failures = [];
  const failedPackages = new Set();
  for (const line of text.split(/\r?\n/)) {
    if (!line.trim()) continue;
    let event;
    try { event = JSON.parse(line); }
    catch {
      raw.push(line.slice(-2048));
      if (raw.length > 20) raw.shift();
      continue;
    }
    if (!event || typeof event !== 'object') continue;
    const packageName = String(event.Package || 'unknown package');
    const test = String(event.Test || '');
    const key = packageName + '\0' + test;
    if (event.Action === 'output') appendTail(tails, key, event.Output || '');
    if (event.Action === 'pass' || event.Action === 'skip') tails.delete(key);
    if (event.Action !== 'fail') continue;
    if (!test && failedPackages.has(packageName)) continue;
    const output = (tails.get(key) || raw).join('').slice(-6000);
    failures.push({ name: packageName + (test ? ' / ' + test : ''), output });
    failedPackages.add(packageName);
    tails.delete(key);
  }
  return failures;
}

function escape(value) {
  return value.replaceAll('%', '%25').replaceAll('\r', '%0D').replaceAll('\n', '%0A');
}

function annotation(failure) {
  return '::error title=Go coverage test failure::' + escape(failure.name + '\n' + failure.output);
}

function renderReport(text, outcome) {
  const failures = collectFailures(text);
  if (failures.length === 0 && outcome === 'failure') {
    failures.push({ name: 'Coverage command failed before a structured test failure was recorded', output: text.slice(-6000) });
  }
  return failures.slice(0, 20).map(annotation);
}

function main() {
  const root = fs.realpathSync(process.cwd());
  const [input, outcome] = process.argv.slice(2);
  if (!input) throw new Error('A project-local Go JSON log is required');
  const target = path.resolve(root, input);
  const relative = path.relative(root, fs.existsSync(target) ? fs.realpathSync(target) : target);
  if (relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) throw new Error('Log escapes the project');
  if (!fs.existsSync(target)) {
    process.stdout.write('Coverage log is unavailable; original outcome: ' + (outcome || 'not run') + '\n');
    return;
  }
  const text = fs.readFileSync(target, 'utf8');
  const report = renderReport(text, outcome);
  for (const item of report) process.stdout.write(item + '\n');
  process.stdout.write('Coverage diagnostics: ' + report.length + ' failure annotation(s).\n');
  if (report.length > 0 && outcome === 'success') process.exitCode = 1;
}

module.exports = { collectFailures, annotation, renderReport };
if (require.main === module) main();
