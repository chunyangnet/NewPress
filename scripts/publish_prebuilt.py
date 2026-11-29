#!/usr/bin/env python3
"""Publish reviewed prebuilt artifacts without transferring a private signing key."""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import zipfile

ROOT = Path(__file__).resolve().parents[1]
OUT = ROOT / 'output/publication'
REPO = 'chunyangnet/NewPress'
MIRROR = 'https://gitee.com/chunyangnet_0/newpress.git'


def command(*args, **kwargs):
    return subprocess.check_output(args, cwd=ROOT, **kwargs)


def api(path):
    return json.loads(command('gh', 'api', f'repos/{REPO}/{path}'))


def sha(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def request():
    value = json.loads(os.environ['NEWPRESS_PUBLICATION_REQUEST'])
    for field in ('source', 'tag_object', 'channel', 'previous_channel'):
        if not re.fullmatch('[a-f0-9]{40}', value[field]):
            raise ValueError('invalid commit: ' + field)
    if not re.fullmatch(r'v[0-9]+\.[0-9]+\.[0-9]+-beta\.[0-9]+', value['tag']):
        raise ValueError('publication requires a fixed beta tag')
    for name, digest in value['assets'].items():
        if not re.fullmatch(r'[A-Za-z0-9_.-]+', name) or not re.fullmatch('[a-f0-9]{64}', digest):
            raise ValueError('invalid reviewed asset')
    if not value['assets'] or len(value['assets']) > 100 or not isinstance(value['sequence'], int) or value['sequence'] < 1:
        raise ValueError('invalid publication inventory')
    return value


def validate_request(value):
    for field, workflow in (('build_run', 'release-build.yml'), ('ci_run', 'ci.yml')):
        run = api(f'actions/runs/{int(value[field])}')
        if run['head_sha'] != value['source'] or run['conclusion'] != 'success' or run['path'] != '.github/workflows/' + workflow:
            raise ValueError('release validation run does not match: ' + field)
    tag = api('git/ref/tags/' + value['tag'])['object']
    if tag['sha'] != value['tag_object'] or tag['type'] != 'tag':
        raise ValueError('version tag changed')
    target = api('git/tags/' + tag['sha'])['object']
    if target != {'sha': value['source'], 'type': 'commit', 'url': target['url']}:
        raise ValueError('version tag does not name the reviewed source')
    channel = api('git/ref/tags/releases')['object']['sha']
    if channel not in (value['previous_channel'], value['channel']):
        raise ValueError('another publisher changed the channel')
    return channel


def unpack(ref, destination, *, windows_eol=False):
    archive = destination.with_suffix('.zip')
    # Reviewed Windows runtime/source archives may use CRLF for text without
    # explicit attributes. Channel files always retain their exact Git bytes.
    eol = 'true' if windows_eol else 'false'
    environment = dict(os.environ, TZ='CST-8' if windows_eol else 'UTC')
    subprocess.run(['git', '-c', 'core.autocrlf=' + eol, 'archive', '--format=zip', '--output=' + str(archive), ref], cwd=ROOT, env=environment, check=True)
    destination.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(archive) as z:
        for name in z.namelist():
            if not (destination / name).resolve().is_relative_to(destination.resolve()):
                raise ValueError('unsafe source archive')
        z.extractall(destination)
    return archive


def verify_manifest(value, source, channel):
    envelope = json.loads((channel / 'updates/beta.json').read_bytes())
    payload = base64.b64decode(envelope['payload'], validate=True)
    signature = base64.b64decode(envelope['signature'], validate=True)
    public = base64.b64decode((source / 'internal/update/official_ed25519.pub').read_bytes().strip(), validate=True)
    if len(public) != 32 or len(signature) != 64:
        raise ValueError('invalid signing envelope')
    (OUT / 'trusted.der').write_bytes(bytes.fromhex('302a300506032b6570032100') + public)
    (OUT / 'payload.json').write_bytes(payload)
    (OUT / 'signature').write_bytes(signature)
    command('openssl', 'pkeyutl', '-verify', '-pubin', '-inkey', str(OUT / 'trusted.der'), '-keyform', 'DER', '-rawin', '-in', str(OUT / 'payload.json'), '-sigfile', str(OUT / 'signature'))
    manifest = json.loads(payload)
    if manifest['version'] != value['tag'][1:] or manifest['sequence'] != value['sequence'] or manifest['schema'] != 2 or manifest['product'] != 'newpress-core' or not manifest['data_compatible']:
        raise ValueError('unexpected signed manifest')
    platforms = set()
    for artifact in manifest['artifacts']:
        path = channel / artifact['path']
        if not path.resolve().is_relative_to(channel.resolve()) or not path.is_file():
            raise ValueError('unsafe signed artifact path')
        if sha(path) != artifact['sha256'] or path.stat().st_size != artifact['size']:
            raise ValueError('signed package does not match')
        platforms.add((artifact['os'], artifact['arch']))
    if platforms != {('linux', 'amd64'), ('linux', 'arm64'), ('windows', 'amd64')} or len(manifest['artifacts']) != 3:
        raise ValueError('platform inventory does not match')
    return manifest


def publish(value):
    validate_request(value)
    # The mirror already carries this exact reviewed, signed artifact commit.
    # Git transports the original object; rebuilding it would change its ID.
    command('git', '-c', 'http.lowSpeedLimit=1024', '-c', 'http.lowSpeedTime=60', 'fetch', '--no-tags', MIRROR, 'refs/tags/releases', timeout=300)
    if command('git', 'rev-parse', 'FETCH_HEAD').decode().strip() != value['channel']:
        raise ValueError('mirror channel changed')
    source = OUT / 'source'
    source_zip = unpack(value['source'], source, windows_eol=value.get('windows_eol', False))
    channel = OUT / 'channel'
    unpack(value['channel'], channel)
    verify_manifest(value, source, channel)
    files = OUT / 'downloads'
    files.mkdir(exist_ok=True)
    for directory in (OUT / 'artifacts').glob('release-linux-*'):
        for path in directory.iterdir():
            if path.is_file() and path.name in value['assets']:
                shutil.copyfile(path, files / path.name)
    version = value['tag'][1:]
    for path in (channel / 'packages' / version).glob('*.zip'):
        shutil.copyfile(path, files / path.name)
    windows = OUT / 'newpress.exe'
    with zipfile.ZipFile(files / 'newpress-windows-amd64.zip') as z:
        if z.namelist() != ['bin/newpress.exe']:
            raise ValueError('unexpected Windows core package')
        windows.write_bytes(z.read('bin/newpress.exe'))
    runtime_name = f'newpress-{version}-windows-amd64-runtime.zip'
    retained_runtime = channel / 'distributions' / version / runtime_name
    if retained_runtime.is_file():
        # Compression implementations can differ across publisher platforms;
        # retain the reviewed archive instead of rebuilding its compressed bytes.
        with zipfile.ZipFile(retained_runtime) as z:
            if z.testzip() is not None or z.read('bin/newpress.exe') != windows.read_bytes():
                raise ValueError('retained Windows runtime does not match core')
        shutil.copyfile(retained_runtime, files / runtime_name)
    else:
        subprocess.run(['python3', str(source / 'scripts/build_deployment.py'), 'bundle', '--version', version, '--os', 'windows', '--arch', 'amd64', '--commit', value['source'], '--binary', str(windows), '--output', str(files)], cwd=source, check=True)
    source_name = f'newpress-{version}-source.zip'
    retained_source = channel / 'distributions' / version / source_name
    shutil.copyfile(retained_source if retained_source.is_file() else source_zip, files / source_name)
    for name, path in {'BINARY_RELEASES.md': source / 'BINARY_RELEASES.md', 'LICENSE': source / 'LICENSE', 'THIRD_PARTY_LICENSES.txt': source / 'internal/licensing/THIRD_PARTY_LICENSES.txt', 'official_ed25519.pub': source / 'internal/update/official_ed25519.pub', 'DOWNLOAD_SHA256SUMS': channel / 'DOWNLOAD_SHA256SUMS'}.items():
        shutil.copyfile(path, files / name)
    if {p.name for p in files.iterdir()} != set(value['assets']):
        raise ValueError('download inventory differs from reviewed request')
    for name, expected in value['assets'].items():
        if sha(files / name) != expected:
            raise ValueError('reviewed download digest differs: ' + name)
    # GitHub's tag endpoint can omit unpublished drafts; use the reviewed ID.
    release = api('releases/' + str(int(value['release_id'])))
    if release['tag_name'] != value['tag'] or not release['prerelease']:
        raise ValueError('release must be a beta prerelease')
    for name, expected in value['assets'].items():
        existing = next((asset for asset in api(f"releases/{release['id']}/assets?per_page=100") if asset['name'] == name), None)
        if existing and existing['state'] == 'uploaded':
            if existing.get('digest') != 'sha256:' + expected:
                raise ValueError('existing completed asset differs: ' + name)
        else:
            if existing:
                command('gh', 'api', '--method', 'DELETE', f"repos/{REPO}/releases/assets/{existing['id']}")
            subprocess.run(['gh', 'release', 'upload', value['tag'], str(files / name), '--repo', REPO], cwd=ROOT, check=True)
        print('Verified uploaded asset:', name, flush=True)
    uploaded = api(f"releases/{release['id']}/assets?per_page=100")
    if {x['name'] for x in uploaded} != set(value['assets']) or any(x['state'] != 'uploaded' or x.get('digest') != 'sha256:' + value['assets'][x['name']] for x in uploaded):
        raise ValueError('final release attachments differ')
    current = validate_request(value)
    if current != value['channel']:
        subprocess.run(['git', 'push', '--force-with-lease=refs/tags/releases:' + current, 'origin', value['channel'] + ':refs/tags/releases'], cwd=ROOT, check=True)
    if api('git/ref/tags/releases')['object']['sha'] != value['channel']:
        raise ValueError('channel publication did not complete')
    subprocess.run(['gh', 'release', 'edit', value['tag'], '--draft=false', '--prerelease', '--latest=false', '--repo', REPO], cwd=ROOT, check=True)
    print('Published', value['tag'], 'with', len(uploaded), 'verified assets and channel', value['channel'], flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('mode', choices=('prepare', 'publish'))
    args = parser.parse_args()
    value = request()
    OUT.mkdir(parents=True, exist_ok=True)
    if args.mode == 'prepare':
        validate_request(value)
        with open(os.environ['GITHUB_OUTPUT'], 'a', encoding='utf-8') as stream:
            stream.write('run_id=' + str(int(value['build_run'])) + '\n')
        print('Reviewed commits, tag and successful CI/build runs verified.')
    else:
        publish(value)


if __name__ == '__main__':
    main()
