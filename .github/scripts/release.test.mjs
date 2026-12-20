import assert from 'node:assert/strict';
import test from 'node:test';
import { atMerge, complete, nextTag, overdue, processChanges, request } from './release.mjs';

test('version labels are optional, exclusive and required for immediate releases', () => {
  assert.equal(request(new Set(['documentation'])).bump, undefined);
  for (const labels of [['release'], ['version:major'], ['version:minor', 'version:patch']])
    assert.throws(() => request(new Set(labels)), /version/i);
  assert.deepEqual(request(new Set(['release', 'version:major'])), { bump: 'major', immediate: true });
});

test('the merge freezes the label set, including removals and duplicate events', () => {
  const events = [
    { event: 'labeled', label: { name: 'version:minor' } },
    { event: 'unlabeled', label: { name: 'version:minor' } },
    { event: 'labeled', label: { name: 'version:patch' } },
    { event: 'labeled', label: { name: 'version:patch' } },
    { event: 'merged', commit_id: 'abc', created_at: '2026-12-11T19:00:00Z' },
    { event: 'labeled', label: { name: 'release' } }
  ];
  assert.deepEqual(atMerge(events, 'abc'), {
    bump: 'patch', immediate: false, merged: '2026-12-11T19:00:00Z'
  });
  assert.throws(() => atMerge(events, 'missing'), /Missing merge/);
});

async function tags(mode, changes, base) {
  const result = [];
  await processChanges(mode, base, changes, (previous, batch, sha) => {
    const tag = nextTag(previous, batch);
    result.push([tag, sha]);
    return tag;
  }, () => 'tip');
  return result;
}

test('an immediate patch includes a pending minor and leaves later work for Friday', async () => {
  const changes = [
    { bump: 'minor' }, { bump: 'patch', immediate: true, sha: 'fix' }, { bump: 'patch' }
  ];
  assert.deepEqual(await tags('push', changes, 'v1.3.2'), [['v1.4.0', 'fix']]);
  assert.deepEqual(await tags('schedule', changes, 'v1.3.2'), [['v1.4.0', 'fix'], ['v1.4.1', 'tip']]);
});

test('only outstanding requests count, once per batch', async () => {
  const patches = [{ bump: 'patch' }, { bump: 'patch' }];
  for (const mode of ['push', 'schedule', 'workflow_dispatch'])
    assert.deepEqual(await tags(mode, []), []);
  assert.deepEqual(await tags('push', patches), []);
  assert.deepEqual(await tags('workflow_dispatch', patches), [['v0.0.1', 'tip']]);
  assert.deepEqual(await tags('schedule', patches, 'v1.0.9'), [['v1.0.10', 'tip']]);
  const major = { bump: 'major', immediate: true, sha: 'breaking' };
  assert.deepEqual(await tags('push', [...patches, major], 'v1.4.9'), [['v2.0.0', 'breaking']]);
});

test('a failed publication stops later batches', async () => {
  const changes = [{ bump: 'patch', immediate: true }, { bump: 'minor', immediate: true }];
  let attempts = 0;
  await assert.rejects(processChanges('push', 'v1.0.0', changes, () => {
    attempts++;
    throw Error('dispatch failed');
  }), /dispatch failed/);
  assert.equal(attempts, 1);
});

test('audit uses Friday at 4 PM Eastern in both seasons and allows one hour for immediate releases', () => {
  for (const cutoff of ['2026-12-11T21:00:00Z', '2026-07-10T20:00:00Z']) {
    const time = Date.parse(cutoff);
    const change = { merged: new Date(time - 1000) };
    assert.equal(overdue(change, new Date(time - 1)), false);
    assert.equal(overdue(change, new Date(time)), true);
    assert.equal(overdue({ merged: new Date(time + 1) }, new Date(time + 86400000)), false);
    assert.equal(overdue({ ...change, immediate: true }, new Date(time - 1)), false);
    assert.equal(overdue({ ...change, immediate: true }, new Date(time)), true);
    const after = { immediate: true, merged: new Date(time + 1000) };
    assert.equal(overdue(after, new Date(time + 3601000)), true);
  }
});

test('only a complete published release can advance the baseline', () => {
  const assets = ['darwin_arm64.tar.gz', 'darwin_amd64.tar.gz', 'linux_arm64.tar.gz',
    'linux_amd64.tar.gz', 'checksums.txt'].map(name => ({ name: 'esheep_1.2.0_' + name, size: 42, state: 'uploaded' }));
  assert.equal(complete(undefined), false);
  assert.equal(complete({ draft: true, assets }), false);
  const published = { tag_name: 'v1.2.0', draft: false, assets };
  assert.equal(complete(published), true);
  assert.throws(() => complete({ ...published, tag_name: 'v1.2.1' }), /missing/);
  assets[2].size = 0;
  assert.throws(() => complete(published), /linux_arm64/);
});
