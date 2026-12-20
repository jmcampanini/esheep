import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { setTimeout as wait } from 'node:timers/promises';
import { pathToFileURL } from 'node:url';

process.env.TZ = 'America/New_York';
const project = 'esheep';
const bumps = ['patch', 'minor', 'major'];

export function request(labels) {
  const versions = bumps.filter(bump => labels.has('version:' + bump));
  const immediate = labels.has('release');
  if (versions.length > 1) throw Error('Choose only one version label.');
  if (immediate && !versions.length) throw Error('Add a version label to release on merge.');
  if (versions[0] === 'major' && !immediate) throw Error('A major version requires release.');
  return { bump: versions[0], immediate };
}

export function atMerge(events, sha) {
  const labels = new Set();
  for (const event of events) {
    if (event.event === 'labeled') labels.add(event.label.name);
    if (event.event === 'unlabeled') labels.delete(event.label.name);
    if (event.event === 'merged' && event.commit_id === sha)
      return { ...request(labels), merged: event.created_at };
  }
  throw Error('Missing merge event for ' + sha);
}

export function nextTag(base, changes) {
  const bump = bumps.findLast(level => changes.some(change => change.bump === level));
  if (!bump) return;
  const [major, minor, patch] = base.slice(1).split('.').map(BigInt);
  if (bump === 'major') return 'v' + (major + 1n) + '.0.0';
  if (bump === 'minor') return 'v' + major + '.' + (minor + 1n) + '.0';
  return 'v' + major + '.' + minor + '.' + (patch + 1n);
}

export function overdue({ immediate, merged }, now) {
  const since = new Date(merged);
  if (immediate && now - since >= 3600000) return true;
  const friday = new Date(now);
  friday.setHours(16, 0, 0, 0);
  friday.setDate(friday.getDate() - (friday.getDay() + 2) % 7);
  if (friday > now) friday.setDate(friday.getDate() - 7);
  return since <= friday;
}

function run(program, ...args) {
  return execFileSync(program, args, { encoding: 'utf8', maxBuffer: 32 * 1024 * 1024 }).trim();
}

function api(path, ...args) {
  return JSON.parse(run('gh', 'api', '-H', 'X-GitHub-Api-Version: 2026-03-10',
    'repos/' + process.env.GITHUB_REPOSITORY + '/' + path, ...args));
}

function list(path) {
  return api(path + '?per_page=100', '--paginate', '--slurp').flat();
}

function pending(base) {
  const range = base ? base + '..HEAD' : 'HEAD';
  const commits = run('git', 'rev-list', '--first-parent', '--reverse', range);
  const changes = [];
  for (const sha of commits.split('\n').filter(Boolean)) {
    const pr = list('commits/' + sha + '/pulls').find(pr => pr.merge_commit_sha === sha);
    if (!pr) {
      if (run('git', 'show', '-s', '--format=%s', sha).match(/\(#\d+\)$/))
        throw Error('Missing squash pull request for ' + sha);
      continue;
    }
    const change = atMerge(list('issues/' + pr.number + '/timeline'), sha);
    if (change.bump) changes.push({ ...change, sha, number: pr.number });
  }
  return changes;
}

function release(tag) {
  return list('releases').find(r => r.tag_name === tag);
}

export function complete(record) {
  if (!record || record.draft) return false;
  verifyAssets(record);
  return true;
}

function verifyAssets(record) {
  const prefix = project + '_' + record.tag_name.slice(1) + '_';
  const names = record.assets.filter(a => a.state === 'uploaded' && a.size > 0).map(a => a.name);
  for (const suffix of ['linux_amd64.tar.gz', 'linux_arm64.tar.gz', 'darwin_amd64.tar.gz',
    'darwin_arm64.tar.gz', 'checksums.txt']) {
    if (!names.includes(prefix + suffix))
      throw Error('Incomplete release ' + record.tag_name + ': missing ' + suffix);
  }
}

async function publish(tag) {
  const dispatch = api('actions/workflows/release.yml/dispatches', '-f', 'ref=' + tag);
  console.log('Publishing', tag, dispatch.html_url);
  for (;;) {
    await wait(10000);
    const result = api('actions/runs/' + dispatch.workflow_run_id);
    if (result.status !== 'completed') continue;
    if (result.conclusion !== 'success' || !complete(release(tag)))
      throw Error('Publication failed for ' + tag + '. Retry the tag workflow.');
    return;
  }
}

async function decide(mode) {
  const base = run('git', 'tag', '--sort=-v:refname').split('\n')
    .find(tag => /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/.test(tag));
  if (base) run('git', 'merge-base', '--is-ancestor', base, 'HEAD');
  if (base && !complete(release(base))) {
    if (mode === 'audit') throw Error('Unpublished tag ' + base + '. Run the tag workflow.');
    await publish(base);
  }
  const changes = pending(base);
  await processChanges(mode, base, changes, cut);
}

export async function processChanges(mode, base, changes, create, head = () => run('git', 'rev-parse', 'HEAD')) {
  if (mode === 'audit') {
    const missed = changes.filter(change => overdue(change, new Date()));
    if (missed.length) throw Error('Overdue releases for PRs ' + missed.map(c => c.number).join(', '));
    return;
  }
  let previous = base ?? 'v0.0.0';
  let batch = [];
  for (const change of changes) {
    batch.push(change);
    if (!change.immediate) continue;
    previous = await create(previous, batch, change.sha);
    batch = [];
  }
  if (mode !== 'push' && batch.length)
    await create(previous, batch, head());
}

async function cut(base, batch, sha) {
  const tag = nextTag(base, batch);
  console.log('Tagging', sha, tag);
  api('git/refs', '-f', 'ref=refs/tags/' + tag, '-f', 'sha=' + sha);
  await publish(tag);
  return tag;
}

function finish(tag) {
  const draft = release(tag);
  if (!draft?.draft) throw Error('Expected a draft for ' + tag);
  verifyAssets(draft);
  for (const asset of draft.assets) {
    const digest = createHash('sha256').update(readFileSync('dist/' + asset.name)).digest('hex');
    if (asset.digest !== 'sha256:' + digest) throw Error('Digest mismatch for ' + asset.name);
  }
  api('releases/' + draft.id, '-X', 'PATCH', '-F', 'draft=false');
}

if (import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [mode, value] = process.argv.slice(2);
  switch (mode) {
    case 'labels':
      request(new Set(list('issues/' + value + '/labels').map(label => label.name)));
      break;
    case 'published':
      console.log('published=' + complete(release(value)));
      break;
    case 'finish':
      finish(value);
      break;
    case 'push':
    case 'schedule':
    case 'workflow_dispatch':
    case 'audit':
      await decide(mode);
      break;
    default:
      throw Error('Unknown release command');
  }
}
