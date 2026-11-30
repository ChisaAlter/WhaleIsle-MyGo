import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { applyReleaseSlim, assertCapabilities, capabilityPairs, criticalPackagesToPreserve, normalizePackagedCliManifest, optionalNativeEnginesToSlim } from './session-runtime.mjs';
import { emitRuntimeInclude } from './session-runtime-nsis.mjs';
import { inventoryGraph } from './session-runtime-graph.mjs';

function linkDirectory(target, link) {
  fs.mkdirSync(path.dirname(link), { recursive: true });
  fs.symlinkSync(target, link, process.platform === 'win32' ? 'junction' : 'dir');
}

function capabilityNames() {
  const office = capabilityPairs.find(pair => pair.capability === 'office-to-pdf');
  const speech = capabilityPairs.find(pair => pair.capability === 'speech-to-text-sensevoice');
  return {
    officeLoader: office.loader,
    officeWasm: office.engines.find(engine => !engine.optionalNative).name,
    officeNative: office.engines.find(engine => engine.optionalNative).name,
    speechLoader: speech.loader,
    speechEngine: speech.engines[0].name,
  };
}

// One instance store per package, linked the way a staged Host links them.
function stageVendor(root, names, { optional = {}, addons = [], assets = {}, extraLinks = [] } = {}) {
  const stage = path.join(root, 'stage');
  const vendor = path.join(stage, 'runtime/vendor');
  const harness = path.join(vendor, 'deepseek-harness');
  const instances = path.join(harness, 'node_modules/.dsh-instances');
  const links = [];
  const ids = new Map();
  names.forEach((name, position) => {
    const id = `inst-${position + 1}`;
    ids.set(name, id);
    const dir = path.join(instances, id);
    fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(path.join(dir, 'package.json'), JSON.stringify({ name, optionalDependencies: optional[name] }));
    if (addons.includes(name)) fs.writeFileSync(path.join(dir, 'sherpa-onnx.node'), '// native addon');
    if (assets[name]) {
      fs.mkdirSync(path.dirname(path.join(dir, assets[name])), { recursive: true });
      fs.writeFileSync(path.join(dir, assets[name]), '// engine asset');
    }
    linkDirectory(dir, path.join(harness, 'node_modules', name));
    links.push({ path: `node_modules/${name}`, target: `node_modules/.dsh-instances/${id}` });
  });
  for (const link of extraLinks) links.push(link);
  fs.writeFileSync(path.join(harness, '.dsh-runtime-links.json'), JSON.stringify({ version: 1, links }, null, 2));
  fs.writeFileSync(path.join(vendor, 'host-session-runtime.json'), JSON.stringify({ schemaVersion: 1, relocatedLinks: links.length }, null, 2));
  return { stage, vendor, harness, instances, ids };
}

function instanceIdOf(instances, position) {
  return fs.readdirSync(instances).sort()[position];
}

test('slim keeps every capability loader with a working engine and the installer carries both halves', async () => {
  const names = capabilityNames();
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'whale-slim-capability-'));
  try {
    const { stage, vendor, harness, ids } = stageVendor(root, [
      names.officeLoader, names.officeWasm, names.officeNative,
      names.speechLoader, names.speechEngine,
      '@img/sharp-win32-x64', 'regular-utility',
    ], {
      optional: { [names.officeLoader]: { [names.officeNative]: '*' } },
      addons: [names.speechEngine],
      assets: { [names.officeWasm]: 'assets/dsoffice.wasm' },
    });

    const result = await applyReleaseSlim(vendor);

    assert.deepEqual(optionalNativeEnginesToSlim, [names.officeNative]);
    assert.deepEqual(result.removedPackages, [names.officeNative]);
    for (const kept of [names.officeLoader, names.officeWasm, names.speechLoader, names.speechEngine]) {
      assert.ok(fs.existsSync(path.join(harness, 'node_modules', kept)), `slim removed required package ${kept}`);
    }
    assert.equal(fs.existsSync(path.join(harness, 'node_modules', names.officeNative)), false);

    const report = await assertCapabilities(vendor);
    assert.ok(report.capabilities.every(capability => capability.complete), JSON.stringify(report, null, 2));

    const graph = inventoryGraph(vendor, ['runtime-graph.json']);
    fs.writeFileSync(path.join(vendor, 'runtime-graph.json'), JSON.stringify({ schemaVersion: 1, files: graph.files, links: graph.links }, null, 2));
    const nshFile = path.join(root, 'capability-runtime.nsh');
    emitRuntimeInclude(stage, nshFile);
    const nsh = fs.readFileSync(nshFile, 'utf8');
    for (const kept of [names.officeLoader, names.officeWasm, names.speechLoader, names.speechEngine]) {
      assert.ok(nsh.includes(ids.get(kept)), `installer must carry the instance carrying ${kept}`);
    }
    assert.equal(nsh.includes(ids.get(names.officeNative)), false, 'installer must not carry the slimmed native engine');

    // A loader whose engine never made it into the stage is what this gate exists for.
    const broken = stageVendor(path.join(root, 'broken'), [names.officeLoader, names.officeWasm, names.speechLoader], {
      assets: { [names.officeWasm]: 'assets/dsoffice.wasm' },
    });
    await assert.rejects(
      assertCapabilities(broken.vendor),
      error => error.message.includes('speech-to-text-sensevoice') && error.message.includes(`${names.speechEngine} missing`),
    );
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});

test('slim still refuses a retained instance that hard-depends on a removed engine', async () => {
  const names = capabilityNames();
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'whale-slim-required-dep-'));
  try {
    const { vendor, harness, instances } = stageVendor(root, [names.officeNative, 'regular-utility', names.officeWasm], {
      assets: { [names.officeWasm]: 'assets/dsoffice.wasm' },
    });
    const nativeId = instanceIdOf(instances, 0);
    const regularId = instanceIdOf(instances, 1);
    const manifestPath = path.join(harness, '.dsh-runtime-links.json');
    const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));
    manifest.links.push({ path: `node_modules/.dsh-instances/${regularId}/node_modules/${names.officeNative}`, target: `node_modules/.dsh-instances/${nativeId}` });
    fs.writeFileSync(manifestPath, JSON.stringify(manifest, null, 2));

    await assert.rejects(applyReleaseSlim(vendor), /retained instance .* depends on removed target/);
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});

test('slim prunes an optional native engine a retained loader may fall back from', async () => {
  const names = capabilityNames();
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'whale-slim-optional-dep-'));
  try {
    const { vendor, harness, instances } = stageVendor(root, [names.officeLoader, names.officeNative, names.officeWasm], {
      optional: { [names.officeLoader]: { [names.officeNative]: '*' } },
      assets: { [names.officeWasm]: 'assets/dsoffice.wasm' },
    });
    const loaderId = instanceIdOf(instances, 0);
    const nativeId = instanceIdOf(instances, 1);
    const manifestPath = path.join(harness, '.dsh-runtime-links.json');
    const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));
    manifest.links.push({ path: `node_modules/.dsh-instances/${loaderId}/node_modules/${names.officeNative}`, target: `node_modules/.dsh-instances/${nativeId}` });
    fs.writeFileSync(manifestPath, JSON.stringify(manifest, null, 2));

    const result = await applyReleaseSlim(vendor);
    assert.deepEqual(result.removedPackages, [names.officeNative]);
    assert.equal(fs.existsSync(path.join(harness, 'node_modules', names.officeLoader)), true);
    const updated = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));
    assert.ok(updated.links.every(link => !link.target.includes(nativeId)), JSON.stringify(updated.links));
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});

test('slim keeps the native office engine when no usable WASM fallback is installed', async () => {
  const names = capabilityNames();
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'whale-slim-native-only-'));
  try {
    const { vendor, harness } = stageVendor(root, [names.officeLoader, names.officeNative, names.speechLoader, names.speechEngine], {
      optional: { [names.officeLoader]: { [names.officeNative]: '*' } },
      addons: [names.speechEngine],
    });

    const result = await applyReleaseSlim(vendor);

    assert.deepEqual(result.removedPackages, []);
    assert.equal(fs.existsSync(path.join(harness, 'node_modules', names.officeNative)), true);
    const report = await assertCapabilities(vendor);
    const office = report.capabilities.find(capability => capability.capability === 'office-to-pdf');
    assert.equal(office.complete, true, JSON.stringify(office, null, 2));
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});

// The platform engine packages as the loaders' own published manifests declare
// them: @deepseek-ai/libreoffice-kit 0.2.3 and sherpa-onnx-node ^1.13.8
// optionalDependencies. A name no manifest declares is one the installer's module
// graph never holds, so slimming it prunes nothing.
const publishedEnginePackages = {
  '@deepseek-ai/libreoffice-kit': [
    '@deepseek-ai/libreoffice-kit-wasm',
    '@deepseek-ai/libreoffice-kit-darwin-arm64',
    '@deepseek-ai/libreoffice-kit-darwin-x64',
    '@deepseek-ai/libreoffice-kit-win32-arm64',
    '@deepseek-ai/libreoffice-kit-win32-x64',
    '@deepseek-ai/libreoffice-kit-linux-x64-glibc',
    '@deepseek-ai/libreoffice-kit-linux-arm64-glibc',
  ],
  'sherpa-onnx-node': [
    'sherpa-onnx-darwin-arm64',
    'sherpa-onnx-darwin-x64',
    'sherpa-onnx-linux-x64',
    'sherpa-onnx-linux-arm64',
    'sherpa-onnx-win-x64',
    'sherpa-onnx-win-ia32',
  ],
};

test('every engine package slim names is one its loader publishes', () => {
  for (const pair of capabilityPairs) {
    const published = publishedEnginePackages[pair.loader];
    assert.ok(published, `no published manifest pinned for ${pair.loader}`);
    for (const engine of pair.engines) {
      assert.ok(published.includes(engine.name),
        `${pair.loader} publishes no ${engine.name}; slim would find no installed package under that name and ship it anyway`);
    }
  }
});

test('no capability package may be listed for slimming', () => {
  const preserved = new Set(criticalPackagesToPreserve);
  for (const pair of capabilityPairs) {
    assert.ok(preserved.has(pair.loader), `${pair.loader} must be preserved`);
    for (const engine of pair.engines.filter(candidate => !candidate.optionalNative)) {
      assert.ok(preserved.has(engine.name), `${engine.name} must be preserved`);
    }
  }
  for (const slimmed of optionalNativeEnginesToSlim) {
    assert.equal(preserved.has(slimmed), false, `${slimmed} is both slimmed and preserved`);
  }
});

test('normalizePackagedCliManifest resolves workspace ranges so on-demand official bundles use published targets', async () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'cli-manifest-normalize-'));
  try {
    const harness = path.join(root, 'deepseek-harness');
    const cliDir = path.join(harness, 'apps', 'cli');
    fs.mkdirSync(cliDir, { recursive: true });
    fs.mkdirSync(path.join(harness, 'node_modules', '@deepseek-ai', 'cordis'), { recursive: true });
    fs.mkdirSync(path.join(cliDir, 'node_modules', '@deepseek-ai', 'dsh-base'), { recursive: true });
    fs.writeFileSync(path.join(harness, 'package.json'), JSON.stringify({ name: '@deepseek-ai/dsh-root', version: '0.2.2-rc.5' }));
    fs.writeFileSync(path.join(harness, 'node_modules', '@deepseek-ai', 'cordis', 'package.json'), JSON.stringify({ name: '@deepseek-ai/cordis', version: '4.1.2' }));
    fs.writeFileSync(path.join(cliDir, 'node_modules', '@deepseek-ai', 'dsh-base', 'package.json'), JSON.stringify({ name: '@deepseek-ai/dsh-base', version: '0.2.2-rc.5' }));
    const cliManifestPath = path.join(cliDir, 'package.json');
    fs.writeFileSync(cliManifestPath, JSON.stringify({
      name: '@deepseek-ai/dsh',
      version: '0.2.2-rc.5',
      dependencies: {
        '@deepseek-ai/cordis': 'workspace:~',
        '@deepseek-ai/dsh-base': 'workspace:*',
        '@deepseek-ai/dsh-web-app': 'workspace:^',
        '@deepseek-ai/dsh-pinned': 'workspace:0.2.2-rc.5',
        commander: '^15.0.0',
      },
    }, null, 2));

    // Mirror DSH officialBundleInstallTarget()'s source-checkout predicate:
    const isDetectedAsSourceCheckout = manifest =>
      manifest.name === '@deepseek-ai/dsh' &&
      Object.values(manifest.dependencies ?? {}).some(v => typeof v === 'string' && v.startsWith('workspace:'));

    assert.equal(isDetectedAsSourceCheckout(JSON.parse(fs.readFileSync(cliManifestPath, 'utf8'))), true);

    const first = await normalizePackagedCliManifest(harness);
    assert.deepEqual(first, { changed: true, rewritten: 4 });

    const normalized = JSON.parse(fs.readFileSync(cliManifestPath, 'utf8'));
    assert.equal(isDetectedAsSourceCheckout(normalized), false);
    assert.deepEqual(normalized.dependencies, {
      '@deepseek-ai/cordis': '~4.1.2',
      '@deepseek-ai/dsh-base': '0.2.2-rc.5',
      '@deepseek-ai/dsh-web-app': '^0.2.2-rc.5',
      '@deepseek-ai/dsh-pinned': '0.2.2-rc.5',
      commander: '^15.0.0',
    });

    // Idempotent on already-normalized manifests.
    const second = await normalizePackagedCliManifest(harness);
    assert.deepEqual(second, { changed: false, rewritten: 0 });
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});
