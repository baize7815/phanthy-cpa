import { readFileSync, writeFileSync } from 'node:fs';

const release = JSON.parse(readFileSync(0, 'utf8'));
const registryFile = new URL('../registry.json', import.meta.url);
const registry = JSON.parse(readFileSync(registryFile, 'utf8'));
const plugin = registry.plugins.find(({ id }) => id === 'phanthy-bridge');
const match = /^v(\d+\.\d+\.\d+)$/.exec(release.tagName);
if (!match || release.isDraft || release.isPrerelease || !plugin) {
  throw new Error('Expected a public stable Phanthy Bridge release.');
}
const [, version] = match;
const artifacts = [['linux', 'amd64'], ['linux', 'arm64'], ['windows', 'amd64']].map(([goos, goarch]) => {
  const name = `${plugin.id}_${version}_${goos}_${goarch}.zip`;
  const asset = release.assets.find((item) => item.name === name);
  const url = `https://github.com/baize7815/phanthy-cpa/releases/download/${release.tagName}/${name}`;
  if (asset?.url !== url || !/^sha256:[a-f0-9]{64}$/.test(asset.digest) || !(asset.size > 0)) {
    throw new Error(`Release is missing a published ZIP with a digest for ${goos}/${goarch}.`);
  }
  return { goos, goarch, url, sha256: asset.digest.slice(7), size: asset.size };
});

if (plugin.install.type === 'direct' && plugin.version !== version) {
  const previous = { version: plugin.version, install: plugin.install };
  plugin.versions = [previous, ...(plugin.versions ?? []).filter((item) => item.version !== version)];
}
registry.schema_version = 2;
plugin.version = version;
plugin.install = { type: 'direct', artifacts };
writeFileSync(registryFile, JSON.stringify(registry, null, 2) + '\n');
